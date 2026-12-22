package rollout_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
)

// upgradeKubernetes is a cluster change that upgrades Kubernetes through
// the port.
func upgradeKubernetes(ctx context.Context, port cluster.Port) error {
	return port.UpgradeKubernetes(ctx, cluster.KubernetesUpgrade{To: "v1.36.8"})
}

func runCluster(t *testing.T, ctx context.Context, f *clustertest.Fake, change rollout.ClusterChange, out *bytes.Buffer) (rollout.Report, error) {
	t.Helper()

	return rollout.RunCluster(ctx, f, []state.Node{worker, cp1, cp2}, change, options(out))
}

func TestClusterChangeRunsAfterTheBaselineThenGatesEveryNode(t *testing.T) {
	f := healthyCluster()
	var out bytes.Buffer

	rep, err := runCluster(t, t.Context(), f, upgradeKubernetes, &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	calls := f.Calls()
	if calls[0].Method != "Pods" || calls[1].Method != "UpgradeKubernetes" {
		t.Fatalf("want the pod baseline, then the change; got %v", calls[:2])
	}
	cp2Gate := slices.IndexFunc(calls, func(c clustertest.Call) bool { return c.Method == "NodeReady" && c.Node == "cp-2" })
	if got, want := methodsFor(calls[2:cp2Gate], "cp-1", true), []string{"NodeReady", "StaticPods", "EtcdHealth", "APIServerReady", "Pods"}; !slices.Equal(got, want) {
		t.Errorf("cp-1 gate\n got %v\nwant %v", got, want)
	}
	if got, want := nodesOf(calls, "NodeReady"), []string{"cp-1", "cp-2", "w-1"}; !slices.Equal(got, want) {
		t.Errorf("gate order %v, want %v", got, want)
	}
	for _, n := range rep {
		if n.State != rollout.Done {
			t.Errorf("%s: %s", n.Node.Hostname, n)
		}
	}
}

func TestClusterChangeThatBreaksAPodStopsAtTheGate(t *testing.T) {
	f := healthyCluster()
	f.PodList = append(f.PodList, pod("app", "broken-1", "w-1", false, "ReplicaSet"))
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method == "UpgradeKubernetes" {
			f.SetPodReady("kube-system/coredns-1", false)
		}
	}
	var out bytes.Buffer

	rep, err := runCluster(t, t.Context(), f, upgradeKubernetes, &out)

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != "cp-1" || !strings.Contains(te.Last, "kube-system/coredns-1") || strings.Contains(te.Last, "broken-1") {
		t.Fatalf("want a cp-1 pod timeout naming coredns-1 only, got %v", err)
	}
	if rep[0].State != rollout.Changed || rep[1].State != rollout.Changed {
		t.Errorf("report %v, want every node changed, gate not passed", rep)
	}
}

func TestClusterChangeWaitsForTheStaticPodsTalosRenders(t *testing.T) {
	f := healthyCluster()
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method == "UpgradeKubernetes" {
			f.SetStaticPod(cp2.Hostname, cluster.StaticPod{Name: "kube-scheduler", Rendered: "v5", Running: "v4", Ready: true})
		}
	}
	var out bytes.Buffer

	_, err := runCluster(t, t.Context(), f, upgradeKubernetes, &out)

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != "cp-2" || !strings.Contains(te.Last, "kube-scheduler runs v4, Talos renders v5") {
		t.Fatalf("want a cp-2 static pod timeout naming kube-scheduler, got %v", err)
	}
}

func TestFailedClusterChangeSkipsTheGate(t *testing.T) {
	f := healthyCluster()
	f.Fail = func(c clustertest.Call) error {
		if c.Method == "UpgradeKubernetes" {
			return errors.New("unsupported upgrade path")
		}

		return nil
	}
	var out bytes.Buffer

	rep, err := runCluster(t, t.Context(), f, upgradeKubernetes, &out)

	if err == nil || !strings.Contains(err.Error(), "unsupported upgrade path") {
		t.Fatalf("want the change's error, got %v", err)
	}
	if got := nodesOf(f.Calls(), "NodeReady"); len(got) != 0 {
		t.Errorf("gate ran after a failed change: %v", got)
	}
	if rep[0].State != rollout.Changing {
		t.Errorf("cp-1: %s, want the outcome unknown", rep[0])
	}
}

func TestCtrlCDoesNotCutOffAClusterChange(t *testing.T) {
	f := healthyCluster()
	ctx, cancel := context.WithCancel(t.Context())
	var cut bool
	change := func(ctx context.Context, port cluster.Port) error {
		cancel()
		cut = ctx.Err() != nil

		return upgradeKubernetes(ctx, port)
	}
	var out bytes.Buffer

	_, err := runCluster(t, ctx, f, change, &out)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled after the change, got %v", err)
	}
	if cut {
		t.Error("Ctrl-C cancelled the running change")
	}
	if got := nodesOf(f.Calls(), "NodeReady"); len(got) != 0 {
		t.Errorf("gate ran after Ctrl-C: %v", got)
	}
}
