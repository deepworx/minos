package talosapi

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"syscall"
	"testing"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/deepworx/minos/internal/cluster"
)

// A reset like the one a load balancer in front of the API causes: the first
// connection is reset mid-request, and the next eviction must dial a new
// connection and get through.
func TestEvictionAfterAConnectionResetIsTransientAndReconnects(t *testing.T) {
	var requests, conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			resetConnection(t, w)

			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	kc, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL, TLSClientConfig: rest.TLSClientConfig{Insecure: true}})
	if err != nil {
		t.Fatal(err)
	}
	a := &Adapter{kube: kc}
	pod := cluster.Pod{Namespace: "app", Name: "web-1"}

	_, err = a.Evict(t.Context(), pod)
	if !cluster.IsTransient(err) {
		t.Fatalf("first eviction: want a transient error, got %v", err)
	}
	ev, err := a.Evict(t.Context(), pod)
	if err != nil || ev.Outcome != cluster.Evicted {
		t.Fatalf("second eviction: got %v, %v", ev, err)
	}
	if n := conns.Load(); n != 2 {
		t.Errorf("%d connections, want a new one after the reset", n)
	}
}

func resetConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	c, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)

		return
	}
	if err := c.(*tls.Conn).NetConn().(*net.TCPConn).SetLinger(0); err != nil {
		t.Error(err)
	}
	c.Close() //nolint:errcheck
}

func TestTransientClassification(t *testing.T) {
	pods := schema.GroupResource{Resource: "pods"}
	urlErr := func(err error) error { return &url.Error{Op: "Post", URL: "https://k8s:6443/x", Err: err} }
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"connection reset", urlErr(&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}), true},
		{"connection refused", urlErr(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), true},
		{"broken pipe", urlErr(&net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}), true},
		{"EOF", urlErr(io.EOF), true},
		{"unexpected EOF", urlErr(io.ErrUnexpectedEOF), true},
		{"http2 connection lost", urlErr(errors.New("http2: client connection lost")), true},
		{"i/o timeout", urlErr(&net.OpError{Op: "read", Net: "tcp", Err: timeoutErr{}}), true},
		{"apiserver unavailable", apierrors.NewServiceUnavailable("etcd leader changed"), true},
		{"apiserver timeout", apierrors.NewTimeoutError("request timed out", 1), true},
		{"Talos API unavailable", grpcstatus.Error(codes.Unavailable, "connection error"), true},
		{"webhook call timeout", webhookCallFailed(`Post "https://eviction-webhook.web.svc:443/admission/pod-eviction?timeout=10s": context deadline exceeded`), true},
		{"webhook client timeout", webhookCallFailed(`Post "https://wh.svc:443/x?timeout=10s": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`), true},
		{"webhook i/o timeout", webhookCallFailed(`Post "https://wh.svc:443/x": dial tcp 10.96.0.20:443: i/o timeout`), true},
		{"webhook connection refused", webhookCallFailed(`Post "https://wh.svc:443/x": dial tcp 10.96.0.20:443: connect: connection refused`), true},
		{"webhook connection reset", webhookCallFailed(`Post "https://wh.svc:443/x": read tcp 10.0.0.1:5000->10.96.0.20:443: read: connection reset by peer`), true},
		{"webhook EOF", webhookCallFailed(`Post "https://wh.svc:443/x": EOF`), true},
		{"webhook without endpoints", webhookCallFailed(`Post "https://wh.svc:443/x": no endpoints available for service "eviction-webhook"`), true},
		{"webhook denial", apierrors.NewForbidden(pods, "web-1", errors.New(`admission webhook "pod-eviction.example.com" denied the request: zone not ready`)), false},
		{"webhook denial with 500", &apierrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Code: 500, Reason: metav1.StatusReasonInternalError, Message: `admission webhook "wh" denied the request: context deadline exceeded`}}, false},
		{"webhook answered with an error", webhookCallFailed(`an error on the server ("boom") has prevented the request from succeeding`), false},
		{"webhook REST client", apierrors.NewInternalError(errors.New(`failed calling webhook "wh": could not get REST client: no CA`)), false},
		{"internal error without webhook", apierrors.NewInternalError(errors.New("context deadline exceeded")), false},
		{"webhook text without internal error", apierrors.NewBadRequest(`failed calling webhook "wh": failed to call webhook: Post "https://wh.svc:443/x": context deadline exceeded`), false},
		{"forbidden", apierrors.NewForbidden(pods, "web-1", errors.New("no")), false},
		{"not found", apierrors.NewNotFound(pods, "web-1"), false},
		{"conflict", apierrors.NewConflict(pods, "web-1", errors.New("changed")), false},
		{"invalid", apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "web-1", nil), false},
		{"Talos permission denied", grpcstatus.Error(codes.PermissionDenied, "no"), false},
		{"other", errors.New("boom"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cluster.IsTransient(transient(t.Context(), tt.err)); got != tt.want {
				t.Errorf("transient = %t, want %t for %v", got, tt.want, tt.err)
			}
		})
	}
}

func TestExpiredCallerDeadlineIsNotTransient(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := &url.Error{Op: "Post", URL: "https://k8s:6443/x", Err: context.DeadlineExceeded}

	if cluster.IsTransient(transient(ctx, err)) {
		t.Errorf("the caller's own deadline is marked transient")
	}
}

// webhookCallFailed is the apiserver's error when it could not reach a
// webhook that fails closed: NewInternalError of an ErrCallingWebhook from
// the webhook dispatcher in k8s.io/apiserver.
func webhookCallFailed(cause string) error {
	return apierrors.NewInternalError(fmt.Errorf(`failed calling webhook "pod-eviction.example.com": failed to call webhook: %s`, cause))
}

// The 500 the apiserver returns right after a drain evicted the webhook's
// own backend, as client-go decodes it from the wire.
func TestEvictionWhileAWebhookIsUnreachableIsTransient(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure","message":"Internal error occurred: failed calling webhook \"pod-eviction.example.com\": failed to call webhook: Post \"https://eviction-webhook.web.svc:443/admission/pod-eviction?timeout=10s\": context deadline exceeded","reason":"InternalError","details":{"causes":[{"message":"failed calling webhook \"pod-eviction.example.com\": failed to call webhook: Post \"https://eviction-webhook.web.svc:443/admission/pod-eviction?timeout=10s\": context deadline exceeded"}]},"code":500}`)
	}))
	t.Cleanup(srv.Close)
	kc, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL, TLSClientConfig: rest.TLSClientConfig{Insecure: true}})
	if err != nil {
		t.Fatal(err)
	}
	a := &Adapter{kube: kc}

	_, err = a.Evict(t.Context(), cluster.Pod{Namespace: "web", Name: "web-1"})
	if !cluster.IsTransient(err) {
		t.Fatalf("want a transient error, got %v", err)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
