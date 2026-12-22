package rollout_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
)

// liveApplyRerenderingStaticPods makes cp-1's no-reboot apply re-render
// its kube-apiserver as v5 while its kubelet still runs the Ready v4 pod.
// The kubelet picks v5 up once kubeletCatchesUp says so: first unready,
// on the next poll Ready.
func liveApplyRerenderingStaticPods(kubeletCatchesUp func(staticPodReads int) bool) *clustertest.Fake {
	f := healthyCluster()
	f.DryRuns[cp1.Hostname] = cluster.ApplyResult{Mode: cluster.ModeNoReboot, Changed: true}
	reads := 0
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Node != cp1.Hostname {
			return
		}
		switch c.Method {
		case "Apply":
			f.SetStaticPod(cp1.Hostname, cluster.StaticPod{Name: "kube-apiserver", Rendered: "v5", Running: "v4", Ready: true})
		case "StaticPods":
			reads++
			if !kubeletCatchesUp(reads) {
				return
			}
			p := cluster.StaticPod{Name: "kube-apiserver", Rendered: "v5", Running: "v5"}
			p.Ready = slices.ContainsFunc(f.StaticPodList[cp1.Hostname], func(p cluster.StaticPod) bool {
				return p.Name == "kube-apiserver" && p.Running == "v5"
			})
			f.SetStaticPod(cp1.Hostname, p)
		}
	}

	return f
}

func TestControlPlaneGateWaitsForTheKubeletToRunTheNewStaticPods(t *testing.T) {
	f := liveApplyRerenderingStaticPods(func(reads int) bool { return reads >= 3 })
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	calls := f.Calls()
	var reads []int
	for i, c := range calls {
		if c.Method == "StaticPods" && c.Node == cp1.Hostname {
			reads = append(reads, i)
		}
	}
	if len(reads) < 4 {
		t.Fatalf("cp-1 static pods read %d times, want the old Ready pod, the new unready one, then the new Ready one", len(reads))
	}
	etcdAfterCurrent := slices.IndexFunc(calls[reads[3]:], func(c clustertest.Call) bool { return c.Method == "EtcdHealth" })
	etcdBefore := slices.IndexFunc(calls[reads[0]:reads[3]], func(c clustertest.Call) bool { return c.Method == "EtcdHealth" })
	if etcdBefore >= 0 || etcdAfterCurrent < 0 {
		t.Errorf("etcd and apiserver check ran before the new static pods were Ready: %v", calls)
	}
	cp2Apply := slices.IndexFunc(calls, func(c clustertest.Call) bool { return c.Method == "Apply" && c.Node == cp2.Hostname })
	if cp2Apply < reads[3] {
		t.Error("cp-2 applied before cp-1 ran the new static pods")
	}
	if !strings.Contains(out.String(), "kube-apiserver runs v4, Talos renders v5") {
		t.Errorf("live view does not show the awaited static pod:\n%s", out.String())
	}
}

func TestOldStaticPodThatStaysReadyTimesOutNamingThePod(t *testing.T) {
	f := liveApplyRerenderingStaticPods(func(int) bool { return false })
	var out bytes.Buffer

	rep, err := run(t, t.Context(), f, options(&out))

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != cp1.Hostname || !strings.Contains(te.Error(), "kube-apiserver") {
		t.Fatalf("want a timeout on cp-1 naming kube-apiserver, got %v", err)
	}
	if touched(f.Calls(), cp2.Hostname) {
		t.Error("cp-2 was touched while cp-1 still ran the old static pod")
	}
	if rep[0].State != rollout.Changed {
		t.Errorf("cp-1 state %s, want changed", rep[0])
	}
}

func TestStaticPodsAreNotAwaitedOnWorkers(t *testing.T) {
	f := healthyCluster()
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if got := slices.Compact(nodesOf(f.Calls(), "StaticPods")); !slices.Equal(got, []string{cp1.Hostname, cp2.Hostname}) {
		t.Errorf("static pods read for %v, want only the control planes", got)
	}
}

// A run stopped between cp-1's apply and its gate leaves cp-1 up to date
// but still running the old static pods. The rerun only verifies cp-1, and
// that verification must wait for them too.
func TestRerunAfterAnInterruptedControlPlaneApplyWaitsForTheNewStaticPods(t *testing.T) {
	f := liveApplyRerenderingStaticPods(func(int) bool { return false })
	var out bytes.Buffer
	if _, err := run(t, t.Context(), f, options(&out)); err == nil {
		t.Fatal("first run: want the static pod wait on cp-1 to stop the rollout")
	}
	first := len(f.Calls())
	reads := 0
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method != "StaticPods" || c.Node != cp1.Hostname {
			return
		}
		if reads++; reads == 3 {
			f.SetStaticPod(cp1.Hostname, cluster.StaticPod{Name: "kube-apiserver", Rendered: "v5", Running: "v5", Ready: true})
		}
	}

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("rerun: %v\n%s", err, out.String())
	}

	rerun := f.Calls()[first:]
	if got := nodesOf(rerun, "Apply"); !slices.Equal(got, []string{cp2.Hostname, worker.Hostname}) {
		t.Errorf("rerun applied %v, want cp-2 then w-1", got)
	}
	if reads < 4 {
		t.Errorf("rerun verified cp-1 after %d static pod reads, before its kubelet ran the new kube-apiserver", reads)
	}
}

// Talos renders the new static pods asynchronously after the apply
// returns, so the first read may still show the old definition as the
// rendered one.
func TestStaticPodsRenderedOnlyAfterTheFirstReadAreAwaited(t *testing.T) {
	f := healthyCluster()
	f.DryRuns[cp1.Hostname] = cluster.ApplyResult{Mode: cluster.ModeNoReboot, Changed: true}
	reads := 0
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method != "StaticPods" || c.Node != cp1.Hostname {
			return
		}
		reads++
		switch reads {
		case 2:
			f.SetStaticPod(cp1.Hostname, cluster.StaticPod{Name: "kube-apiserver", Rendered: "v5", Running: "v4", Ready: true})
		case 4:
			f.SetStaticPod(cp1.Hostname, cluster.StaticPod{Name: "kube-apiserver", Rendered: "v5", Running: "v5", Ready: true})
		}
	}
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if reads < 4 {
		t.Errorf("gate passed after %d static pod reads, before the kubelet ran the pod Talos rendered late", reads)
	}
}
