package talosapi

import (
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	utilnet "k8s.io/apimachinery/pkg/util/net"

	"github.com/deepworx/minos/internal/cluster"
)

// transient marks err cluster.Transient when the call got no answer from
// the API: the connection was refused, reset or closed, or timed out, or
// the API said it is unavailable for now. A real answer, such as 403, 404,
// 409 or 422, stays as it is, and so does an error after ctx ended: the
// caller's own deadline or Ctrl-C. An admission webhook the apiserver could
// not reach counts as no answer too: its backend may just be moving to
// another node, often evicted by this very drain.
//
// Retrying such a call reaches the API again: client-go drops a reset or
// closed connection from its pool and dials a new one on the next request,
// and the gRPC client of the Talos API reconnects by itself.
func transient(ctx context.Context, err error) error {
	if err == nil || ctx.Err() != nil || !isTransient(err) {
		return err
	}

	return cluster.Transient(err)
}

func isTransient(err error) bool {
	var status apierrors.APIStatus
	if errors.As(err, &status) {
		return apierrors.IsServiceUnavailable(err) || apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) ||
			webhookUnreachable(err)
	}
	if st, ok := grpcstatus.FromError(err); ok && st.Code() != codes.Unknown {
		return st.Code() == codes.Unavailable
	}

	return utilnet.IsConnectionReset(err) ||
		utilnet.IsConnectionRefused(err) ||
		errors.Is(err, syscall.EPIPE) ||
		utilnet.IsProbableEOF(err) ||
		utilnet.IsHTTP2ConnectionLost(err) ||
		utilnet.IsTimeout(err)
}

// webhookUnreachable reports the apiserver's answer when it could not
// reach an admission webhook that fails closed. Its webhook dispatcher
// (k8s.io/apiserver) returns an InternalError with the message
//
//	failed calling webhook "<name>": failed to call webhook: <client error>
//
// and only a client error from webhookTransportFailures makes it transient.
// A denial, `admission webhook "<name>" denied the request`, is a real
// answer, and so is a generic InternalError.
func webhookUnreachable(err error) bool {
	if !apierrors.IsInternalError(err) {
		return false
	}
	msg := err.Error()
	_, clientErr, ok := strings.Cut(msg, "failed to call webhook: ")
	if !ok || !strings.Contains(msg, "failed calling webhook ") {
		return false
	}

	return slices.ContainsFunc(webhookTransportFailures, func(f string) bool {
		return strings.Contains(clientErr, f)
	})
}

var webhookTransportFailures = []string{
	"context deadline exceeded",
	"Client.Timeout exceeded",
	"i/o timeout",
	"connection refused",
	"connection reset by peer",
	"no route to host",
	"no endpoints available for service",
	"EOF",
}
