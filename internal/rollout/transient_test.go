package rollout_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
)

var errReset = cluster.Transient(errors.New(`Post "https://k8s.example:6443/api/v1/namespaces/kube-system/pods/coredns-1/eviction": read tcp: connection reset by peer`))

// failOnce makes the first call that match accepts fail with err.
func failOnce(f *clustertest.Fake, err error, match func(c clustertest.Call) bool) {
	failed := false
	f.Fail = func(c clustertest.Call) error {
		if failed || !match(c) {
			return nil
		}
		failed = true

		return err
	}
}

func retryingOptions(out *bytes.Buffer) rollout.Options {
	opts := options(out)
	opts.Timeouts.Eviction = rollout.Backoff{Initial: time.Second, Max: 4 * time.Second, GiveUp: 10 * time.Second}

	return opts
}

func TestTransientEvictionErrorIsRetried(t *testing.T) {
	f := healthyCluster()
	failOnce(f, errReset, func(c clustertest.Call) bool { return c.Method == "Evict" && c.Pod == "kube-system/coredns-1" })
	var out bytes.Buffer
	opts := retryingOptions(&out)
	slept := recordSleeps(&opts)

	if _, err := run(t, t.Context(), f, opts); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if n := evictionsOf(f.Calls(), "kube-system/coredns-1"); n != 2 {
		t.Errorf("coredns-1 evicted %d times, want 2", n)
	}
	if want := []time.Duration{time.Second}; !slices.Equal(*slept, want) {
		t.Errorf("backoff waits %v, want %v", *slept, want)
	}
	if !strings.Contains(out.String(), "connection reset by peer, retry in 1s") {
		t.Errorf("live view does not show the retry:\n%s", out.String())
	}
}

func TestTransientErrorOnCordonOrUncordonIsRetried(t *testing.T) {
	for _, method := range []string{"Cordon", "Uncordon"} {
		t.Run(method, func(t *testing.T) {
			f := healthyCluster()
			failOnce(f, cluster.Transient(errors.New("EOF")), func(c clustertest.Call) bool { return c.Method == method && c.Node == "cp-1" })
			var out bytes.Buffer
			opts := retryingOptions(&out)
			recordSleeps(&opts)

			if _, err := run(t, t.Context(), f, opts); err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}

			if got := nodesOf(f.Calls(), method); slices.Index(got, "cp-2") != 2 {
				t.Errorf("%s calls %v, want cp-1 twice, then cp-2", method, got)
			}
			if f.Cordoned["cp-1"] {
				t.Error("cp-1 left cordoned")
			}
		})
	}
}

func TestTransientErrorOnTheCordonStateOfAnUpToDateNodeIsRetried(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["cp-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot}
	failOnce(f, cluster.Transient(errors.New("connection reset by peer")), func(c clustertest.Call) bool { return c.Method == "NodeCordoned" })
	var out bytes.Buffer
	opts := retryingOptions(&out)
	recordSleeps(&opts)

	if _, err := run(t, t.Context(), f, opts); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	reads := slices.DeleteFunc(nodesOf(f.Calls(), "NodeCordoned"), func(n string) bool { return n != "cp-1" })
	if len(reads) != 2 {
		t.Errorf("%d NodeCordoned calls for cp-1, want 2", len(reads))
	}
}

func TestTransientGateReadIsRetried(t *testing.T) {
	f := healthyCluster()
	failOnce(f, errReset, func(c clustertest.Call) bool { return c.Method == "NodeReady" && c.Node == "cp-1" })
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, retryingOptions(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if !strings.Contains(out.String(), "connection reset by peer") {
		t.Errorf("live view does not show the failed read:\n%s", out.String())
	}
}

func TestNonTransientErrorStopsTheDrainAtOnce(t *testing.T) {
	forbidden := errors.New(`pods "coredns-1" is forbidden: User "admin" cannot create resource "pods/eviction"`)
	f := healthyCluster()
	f.Fail = func(c clustertest.Call) error {
		if c.Method == "Evict" {
			return forbidden
		}

		return nil
	}
	opts := retryingOptions(&bytes.Buffer{})
	slept := recordSleeps(&opts)

	rep, err := run(t, t.Context(), f, opts)

	if !errors.Is(err, forbidden) {
		t.Fatalf("want the 403, got %v", err)
	}
	if n := evictionsOf(f.Calls(), "kube-system/coredns-1"); n != 1 || len(*slept) != 0 {
		t.Errorf("evicted %d times after waits %v, want once without retry", n, *slept)
	}
	if !f.Cordoned["cp-1"] || rep[0].State != rollout.Draining {
		t.Errorf("cp-1 not left cordoned while draining: %v", rep[0])
	}
}

func TestTransientErrorsGiveUpAfterTheBackoff(t *testing.T) {
	f := healthyCluster()
	f.Fail = func(c clustertest.Call) error {
		if c.Method == "Evict" {
			return errReset
		}

		return nil
	}
	opts := retryingOptions(&bytes.Buffer{})
	slept := recordSleeps(&opts)

	_, err := run(t, t.Context(), f, opts)

	if !cluster.IsTransient(err) {
		t.Fatalf("want the connection reset, got %v", err)
	}
	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second}; !slices.Equal(*slept, want) {
		t.Errorf("backoff waits %v, want %v", *slept, want)
	}
	if !f.Cordoned["cp-1"] {
		t.Error("cp-1 not left cordoned")
	}
}
