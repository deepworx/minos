package rollout_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
)

var (
	worker = state.Node{Hostname: "w-1", Address: "192.0.2.11", Role: state.RoleWorker}
	cp1    = state.Node{Hostname: "cp-1", Address: "192.0.2.1", Role: state.RoleControlPlane}
	cp2    = state.Node{Hostname: "cp-2", Address: "192.0.2.2", Role: state.RoleControlPlane}
)

// targets are declared worker first, to show that the rollout reorders them.
func targets() []rollout.Target {
	var ts []rollout.Target
	for _, n := range []state.Node{worker, cp1, cp2} {
		ts = append(ts, rollout.Target{Node: n, Config: []byte("config of " + n.Hostname)})
	}

	return ts
}

func pod(ns, name, node string, ready bool, ownerKind string) cluster.Pod {
	return cluster.Pod{
		Namespace: ns, Name: name, NodeName: node, Phase: "Running", Ready: ready,
		Owners: []cluster.Owner{{Kind: ownerKind, Name: name + "-owner"}},
	}
}

// healthyCluster is a cluster where every reboot-mode apply goes through
// cleanly.
func healthyCluster() *clustertest.Fake {
	all := []string{worker.Hostname, cp1.Hostname, cp2.Hostname}
	f := &clustertest.Fake{
		DryRuns:   map[string]cluster.ApplyResult{},
		BootIDs:   map[string]string{},
		Ready:     map[string]bool{},
		APIServer: map[string]bool{cp1.Hostname: true, cp2.Hostname: true},
		Etcd: cluster.EtcdHealth{Members: []cluster.EtcdMember{
			{Hostname: cp1.Hostname, LeaderID: 7},
			{Hostname: cp2.Hostname, LeaderID: 7},
		}},
		StaticPodList: map[string][]cluster.StaticPod{
			cp1.Hostname: currentStaticPods("v4"),
			cp2.Hostname: currentStaticPods("v4"),
		},
		PodList: []cluster.Pod{
			pod("app", "web-1", worker.Hostname, true, "ReplicaSet"),
			pod("kube-system", "cilium-w", worker.Hostname, true, "DaemonSet"),
			pod("kube-system", "coredns-1", cp1.Hostname, true, "ReplicaSet"),
		},
	}
	for _, h := range all {
		f.DryRuns[h] = cluster.ApplyResult{Mode: cluster.ModeReboot, Changed: true, Diff: "+x\n"}
		f.BootIDs[h] = "boot-" + h
		f.Ready[h] = true
	}

	return f
}

var staticPodNames = []string{"kube-apiserver", "kube-controller-manager", "kube-scheduler"}

// currentStaticPods are control-plane static pods whose kubelet runs, Ready,
// the definition Talos renders.
func currentStaticPods(definition string) []cluster.StaticPod {
	var pods []cluster.StaticPod
	for _, name := range staticPodNames {
		pods = append(pods, cluster.StaticPod{Name: name, Rendered: definition, Running: definition, Ready: true})
	}

	return pods
}

func fastTimeouts() rollout.Timeouts {
	return rollout.Timeouts{
		Poll:          time.Millisecond,
		Step:          time.Second,
		Install:       time.Second,
		ClusterChange: time.Second,
		Drain:         50 * time.Millisecond,
		Reboot:        50 * time.Millisecond,
		NodeReady:     50 * time.Millisecond,
		ControlPlane:  50 * time.Millisecond,
		Pods:          50 * time.Millisecond,
	}
}

func options(out *bytes.Buffer) rollout.Options {
	return rollout.Options{
		ControlPlanes: []state.Node{cp1, cp2},
		Timeouts:      fastTimeouts(),
		Out:           out,
	}
}

func run(t *testing.T, ctx context.Context, f *clustertest.Fake, opts rollout.Options) (rollout.Report, error) {
	t.Helper()

	return rollout.Run(ctx, f, rollout.Apply{}, targets(), opts)
}

// nodesOf lists the nodes of the calls to method, in call order.
func nodesOf(calls []clustertest.Call, method string) []string {
	var nodes []string
	for _, c := range calls {
		if c.Method == method {
			nodes = append(nodes, c.Node)
		}
	}

	return nodes
}

// methodsFor lists the methods called for node, collapsing repeated polls.
func methodsFor(calls []clustertest.Call, node string, alsoClusterWide bool) []string {
	var ms []string
	for _, c := range calls {
		if c.Node != node && !(alsoClusterWide && c.Node == "") {
			continue
		}
		if len(ms) > 0 && ms[len(ms)-1] == c.Method {
			continue
		}
		ms = append(ms, c.Method)
	}

	return ms
}

func touched(calls []clustertest.Call, node string) bool {
	return slices.ContainsFunc(calls, func(c clustertest.Call) bool { return c.Node == node })
}

func TestControlPlanesGoFirstAndStrictlySerial(t *testing.T) {
	f := healthyCluster()
	var out bytes.Buffer

	_, err := run(t, t.Context(), f, options(&out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if got, want := nodesOf(f.Calls(), "Apply"), []string{"cp-1", "cp-2", "w-1"}; !slices.Equal(got, want) {
		t.Errorf("apply order %v, want %v", got, want)
	}
	// Serial: no call for a node happens after the next node's apply.
	calls := f.Calls()
	lastOf := func(node string) int {
		last := -1
		for i, c := range calls {
			if c.Node == node {
				last = i
			}
		}

		return last
	}
	firstApply := func(node string) int {
		return slices.IndexFunc(calls, func(c clustertest.Call) bool { return c.Method == "Apply" && c.Node == node })
	}
	if lastOf("cp-1") > firstApply("cp-2") || lastOf("cp-2") > firstApply("w-1") {
		t.Errorf("nodes overlap: %v", calls)
	}
}

func TestGateRunsInOrderAfterARebootApply(t *testing.T) {
	f := healthyCluster()
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	// Cluster-wide calls (baseline, etcd, all pods) show up between the
	// node's own calls.
	want := []string{
		"Pods",                                                    // baseline
		"DryRunApply", "BootID", "NodeCordoned", "Cordon", "Pods", // decide, boot ID, drain: list
		"Evict", "Pods", // evict coredns, wait until gone
		"Apply", "BootID", "NodeReady", "Uncordon", "StaticPods", "EtcdHealth", "APIServerReady", "Pods",
	}
	got := methodsFor(f.Calls(), "cp-1", true)
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("cp-1 calls\n got %v\nwant %v", got, want)
	}
	if f.Cordoned["cp-1"] || f.Cordoned["w-1"] {
		t.Errorf("nodes left cordoned: %v", f.Cordoned)
	}
}

func TestDrainEvictsOnlyMovablePods(t *testing.T) {
	f := healthyCluster()
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	var evicted []string
	for _, c := range f.Calls() {
		if c.Method == "Evict" {
			evicted = append(evicted, c.Pod)
		}
	}
	if want := []string{"kube-system/coredns-1", "app/web-1"}; !slices.Equal(evicted, want) {
		t.Errorf("evicted %v, want %v (DaemonSet pods stay)", evicted, want)
	}
	if !strings.Contains(out.String(), "evict app/web-1") {
		t.Errorf("live view does not show the eviction:\n%s", out.String())
	}
}

func TestLiveApplyDoesNotDrainButRunsTheGate(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["w-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot, Changed: true}
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	got := methodsFor(f.Calls(), "w-1", true)
	want := []string{"DryRunApply", "Apply", "NodeReady", "Pods"}
	if got := got[slices.Index(got, "DryRunApply"):]; !slices.Equal(got, want) {
		t.Errorf("w-1 calls\n got %v\nwant %v", got, want)
	}
	for _, c := range f.Calls() {
		if c.Method == "Apply" && c.Node == "w-1" && c.Mode != cluster.ModeNoReboot {
			t.Errorf("w-1 applied with mode %s", c.Mode)
		}
	}
}

func TestStagedApplyIsReportedAsStagedNotDone(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["w-1"] = cluster.ApplyResult{Mode: cluster.ModeStaged, Changed: true}
	var out bytes.Buffer

	rep, err := run(t, t.Context(), f, options(&out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if rep[2].State != rollout.Staged {
		t.Errorf("w-1 state %s, want staged", rep[2])
	}
	if !strings.Contains(out.String(), "w-1: staged, takes effect at next reboot") {
		t.Errorf("live view does not show the staged apply:\n%s", out.String())
	}
	var printed bytes.Buffer
	rep.Print(&printed)
	if !strings.Contains(printed.String(), "w-1                  staged, takes effect at next reboot") {
		t.Errorf("report does not show the staged apply:\n%s", printed.String())
	}
}

func TestLiveApplyThatBreaksAPodStopsAtTheGate(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["cp-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot, Changed: true}
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method == "Apply" && c.Node == "cp-1" {
			f.SetPodReady("kube-system/coredns-1", false)
		}
	}
	var out bytes.Buffer

	_, err := run(t, t.Context(), f, options(&out))

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || !strings.Contains(te.Last, "kube-system/coredns-1") {
		t.Fatalf("want a pod timeout naming coredns-1, got %v", err)
	}
	if touched(f.Calls(), "cp-2") {
		t.Error("cp-2 was touched after cp-1 failed its gate")
	}
}

func TestUpToDateNodeIsSkipped(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["cp-2"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot}
	var out bytes.Buffer

	rep, err := run(t, t.Context(), f, options(&out))
	if err != nil {
		t.Fatal(err)
	}

	if got := methodsFor(f.Calls(), "cp-2", false); !slices.Equal(got, verifiedOnly("DryRunApply", true)) {
		t.Errorf("cp-2 calls %v, want only the dry run and the verification", got)
	}
	if rep[1].State != rollout.UpToDate {
		t.Errorf("cp-2 state %s", rep[1])
	}
}

func TestPodUnreadyBeforeTheRolloutAndJobPodsDoNotBlock(t *testing.T) {
	f := healthyCluster()
	f.PodList = append(f.PodList,
		pod("app", "broken-1", "w-1", false, "ReplicaSet"),
		pod("batch", "backup-1", "w-1", true, "Job"),
	)
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method == "Apply" {
			f.SetPodReady("batch/backup-1", false)
		}
	}
	var out bytes.Buffer

	rep, err := run(t, t.Context(), f, options(&out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	for _, n := range rep {
		if n.State != rollout.Done {
			t.Errorf("%s: %s", n.Node.Hostname, n)
		}
	}
}

func TestNewlyUnreadyPodBlocksUntilTheTimeoutAndStops(t *testing.T) {
	f := healthyCluster()
	f.PodList = append(f.PodList, pod("db", "pg-0", "w-1", true, "StatefulSet"))
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method == "Apply" && c.Node == "cp-1" {
			f.SetPodReady("db/pg-0", false)
		}
	}
	var out bytes.Buffer

	rep, err := run(t, t.Context(), f, options(&out))

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != "cp-1" || !strings.Contains(te.Last, "db/pg-0") {
		t.Fatalf("want a timeout on cp-1 naming db/pg-0, got %v", err)
	}
	if !strings.Contains(out.String(), "pods not ready: db/pg-0") {
		t.Errorf("live view does not show the awaited pod:\n%s", out.String())
	}
	if rep[0].State != rollout.Changed || rep[1].State != rollout.Untouched {
		t.Errorf("report %v", rep)
	}
}

func TestGateFailureOnANodeLeavesTheNextNodeUntouched(t *testing.T) {
	cases := map[string]func(f *clustertest.Fake){
		"never comes back": func(f *clustertest.Fake) { f.Errs = map[string]error{"cp-1": errors.New("unavailable")} },
		"never Ready":      func(f *clustertest.Fake) { f.Ready["cp-1"] = false },
		"etcd degraded":    func(f *clustertest.Fake) { f.Etcd.Members[1].Errors = []string{"NOSPACE"} },
		"apiserver down":   func(f *clustertest.Fake) { f.APIServer["cp-1"] = false },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			f := healthyCluster()
			f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
				if c.Method == "Apply" && c.Node == "cp-1" {
					breakIt(f)
				}
			}
			var out bytes.Buffer

			_, err := run(t, t.Context(), f, options(&out))

			var te *rollout.TimeoutError
			if !errors.As(err, &te) || te.Node != "cp-1" {
				t.Fatalf("want a timeout on cp-1, got %v", err)
			}
			if touched(f.Calls(), "cp-2") || touched(f.Calls(), "w-1") {
				t.Error("a later node was touched")
			}
		})
	}
}

func TestPDBBlockedEvictionStopsWithTheNodeCordoned(t *testing.T) {
	f := healthyCluster()
	f.Blocks = map[string]clustertest.Block{"kube-system/coredns-1": {Times: clustertest.Forever, Cause: "coredns"}}
	var out bytes.Buffer

	rep, err := run(t, t.Context(), f, options(&out))

	if err == nil || !strings.Contains(err.Error(), `"coredns"`) {
		t.Fatalf("want an error naming the PDB, got %v", err)
	}
	if !f.Cordoned["cp-1"] || !rep[0].Cordoned {
		t.Error("cp-1 not left cordoned")
	}
	if slices.Contains(nodesOf(f.Calls(), "Apply"), "cp-1") {
		t.Error("cp-1 was applied despite the failed drain")
	}
}

func TestConfirmPerNodeAndDeclineStops(t *testing.T) {
	f := healthyCluster()
	var asked []string
	opts := options(&bytes.Buffer{})
	opts.Confirm = func(_ context.Context, n state.Node, _ rollout.Decision) (bool, error) {
		asked = append(asked, n.Hostname)

		return n.Hostname != "cp-2", nil
	}

	rep, err := run(t, t.Context(), f, opts)

	if !errors.Is(err, rollout.ErrDeclined) {
		t.Fatalf("want ErrDeclined, got %v", err)
	}
	if !slices.Equal(asked, []string{"cp-1", "cp-2"}) {
		t.Errorf("asked for %v", asked)
	}
	if got := nodesOf(f.Calls(), "Apply"); !slices.Equal(got, []string{"cp-1"}) {
		t.Errorf("applied %v", got)
	}
	if rep[1].State != rollout.Untouched || touched(f.Calls(), "w-1") {
		t.Errorf("declined node or later node changed: %v", rep)
	}
}

func TestCancelFinishesTheApplyAndReportsEveryNode(t *testing.T) {
	f := healthyCluster()
	ctx, cancel := context.WithCancel(t.Context())
	f.OnCall = func(_ *clustertest.Fake, c clustertest.Call) {
		if c.Method == "Apply" && c.Node == "cp-2" {
			cancel()
		}
	}
	var out bytes.Buffer

	rep, err := run(t, ctx, f, options(&out))

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if !slices.Contains(nodesOf(f.Calls(), "Apply"), "cp-2") {
		t.Error("the apply in flight was cut off")
	}
	var printed bytes.Buffer
	rep.Print(&printed)
	for _, want := range []string{
		"cp-1                 done",
		"cp-2                 changed, rebooting, cordoned",
		"w-1                  untouched",
	} {
		if !strings.Contains(printed.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, printed.String())
		}
	}
}

// recordSleeps makes the rollout's backoff waits instant and records them.
func recordSleeps(opts *rollout.Options) *[]time.Duration {
	var slept []time.Duration
	opts.Sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)

		return ctx.Err()
	}

	return &slept
}

func evictionsOf(calls []clustertest.Call, pod string) int {
	n := 0
	for _, c := range calls {
		if c.Method == "Evict" && c.Pod == pod {
			n++
		}
	}

	return n
}

func TestPDBBlockedEvictionIsRetriedWithExponentialBackoff(t *testing.T) {
	f := healthyCluster()
	f.Blocks = map[string]clustertest.Block{"kube-system/coredns-1": {Times: 4, Cause: "coredns"}}
	var out bytes.Buffer
	opts := options(&out)
	opts.Timeouts.Eviction = rollout.Backoff{Initial: time.Second, Max: 5 * time.Second, GiveUp: time.Minute}
	slept := recordSleeps(&opts)

	if _, err := run(t, t.Context(), f, opts); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second}; !slices.Equal(*slept, want) {
		t.Errorf("backoff waits %v, want %v", *slept, want)
	}
	if n := evictionsOf(f.Calls(), "kube-system/coredns-1"); n != 5 {
		t.Errorf("coredns-1 evicted %d times, want 5", n)
	}
	if !strings.Contains(out.String(), `blocked by PodDisruptionBudget "coredns", retry in 1s`) {
		t.Errorf("live view does not show the retry:\n%s", out.String())
	}
}

func TestExhaustedBackoffStopsCordonedAndNamesThePDB(t *testing.T) {
	tests := []struct {
		name     string
		covering []string
		want     string
	}{
		{"by the PDB whose selector matches the pod", []string{"coredns-pdb"}, "coredns-pdb"},
		{"by the 429's cause when no selector matches", nil, "from-cause"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := healthyCluster()
			f.Blocks = map[string]clustertest.Block{"kube-system/coredns-1": {Times: clustertest.Forever, Cause: "from-cause"}}
			f.PDBs = map[string][]string{"kube-system/coredns-1": tt.covering}
			opts := options(&bytes.Buffer{})
			opts.Timeouts.Eviction = rollout.Backoff{Initial: time.Second, Max: 4 * time.Second, GiveUp: 10 * time.Second}
			slept := recordSleeps(&opts)

			rep, err := run(t, t.Context(), f, opts)

			var blocked *rollout.PDBBlockedError
			if !errors.As(err, &blocked) {
				t.Fatalf("want a PDBBlockedError, got %v", err)
			}
			if !slices.Equal(blocked.PDBs, []string{tt.want}) || blocked.Pod != "kube-system/coredns-1" {
				t.Errorf("blocked by %v on %s, want %s", blocked.PDBs, blocked.Pod, tt.want)
			}
			if !strings.Contains(err.Error(), `PodDisruptionBudget "`+tt.want+`"`) {
				t.Errorf("error does not name the PDB: %v", err)
			}
			// 1+2+4 = 7s < 10s, one more wait of 4s reaches the ceiling.
			if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second}; !slices.Equal(*slept, want) {
				t.Errorf("backoff waits %v, want %v", *slept, want)
			}
			if !f.Cordoned["cp-1"] || !rep[0].Cordoned || rep[0].State != rollout.Draining {
				t.Errorf("cp-1 not left cordoned while draining: %v", rep[0])
			}
			if slices.Contains(nodesOf(f.Calls(), "Apply"), "cp-1") || touched(f.Calls(), "cp-2") {
				t.Error("the rollout went on after the drain failed")
			}
		})
	}
}

func TestPodUnderTwoPDBsStopsAtOnceNamingBoth(t *testing.T) {
	f := healthyCluster()
	f.PDBs = map[string][]string{"kube-system/coredns-1": {"coredns-a", "coredns-b"}}
	opts := options(&bytes.Buffer{})
	opts.Timeouts.Eviction = rollout.Backoff{Initial: time.Second, Max: 4 * time.Second, GiveUp: time.Minute}
	slept := recordSleeps(&opts)

	_, err := run(t, t.Context(), f, opts)

	var blocked *rollout.PDBBlockedError
	if !errors.As(err, &blocked) || !slices.Equal(blocked.PDBs, []string{"coredns-a", "coredns-b"}) {
		t.Fatalf("want a PDBBlockedError naming both PDBs, got %v", err)
	}
	if !strings.Contains(err.Error(), "more than one PodDisruptionBudget") {
		t.Errorf("error does not explain the multi-PDB refusal: %v", err)
	}
	if len(*slept) != 0 {
		t.Errorf("retried a refusal that cannot clear: %v", *slept)
	}
	if !f.Cordoned["cp-1"] {
		t.Error("cp-1 not left cordoned")
	}
}

func TestForceDrainDrainsALiveApply(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["w-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot, Changed: true}
	opts := options(&bytes.Buffer{})
	opts.ForceDrain = true

	if _, err := run(t, t.Context(), f, opts); err != nil {
		t.Fatal(err)
	}

	got := methodsFor(f.Calls(), "w-1", true)
	want := []string{"DryRunApply", "NodeCordoned", "Cordon", "Pods", "Evict", "Pods", "Apply", "NodeReady", "Uncordon", "Pods"}
	if got := got[slices.Index(got, "DryRunApply"):]; !slices.Equal(got, want) {
		t.Errorf("w-1 calls\n got %v\nwant %v", got, want)
	}
	if f.Cordoned["w-1"] {
		t.Error("w-1 left cordoned")
	}
}

func TestNodeCordonedBeforeTheRunStaysCordoned(t *testing.T) {
	for name, runRollout := range map[string]func(t *testing.T, out *bytes.Buffer) (*clustertest.Fake, rollout.Report, error){
		"apply": func(t *testing.T, out *bytes.Buffer) (*clustertest.Fake, rollout.Report, error) {
			f := healthyCluster()
			f.Cordoned = map[string]bool{"cp-2": true}
			rep, err := run(t, t.Context(), f, options(out))

			return f, rep, err
		},
		"upgrade": func(t *testing.T, out *bytes.Buffer) (*clustertest.Fake, rollout.Report, error) {
			f := clusterToUpgrade()
			f.Cordoned = map[string]bool{"cp-2": true}
			rep, err := upgrade(t, f, options(out))

			return f, rep, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer

			f, rep, err := runRollout(t, &out)
			if err != nil {
				t.Fatalf("%v\n%s", err, out.String())
			}

			if !f.Cordoned["cp-2"] || slices.Contains(nodesOf(f.Calls(), "Uncordon"), "cp-2") {
				t.Error("cp-2 was uncordoned although this run did not cordon it")
			}
			if got := rep[1].String(); got != "done, cordoned" {
				t.Errorf("cp-2 reported as %q, want done and cordoned", got)
			}
			if !strings.Contains(out.String(), "cp-2: already cordoned before this run") {
				t.Errorf("output does not say that cp-2 stays cordoned:\n%s", out.String())
			}
			if f.Cordoned["cp-1"] || f.Cordoned["w-1"] {
				t.Errorf("nodes this run cordoned are left cordoned: %v", f.Cordoned)
			}
		})
	}
}

// runGuarded runs the rollout, failing the test instead of hanging when the
// rollout does not return in time.
func runGuarded(t *testing.T, f *clustertest.Fake, opts rollout.Options) (rollout.Report, error) {
	t.Helper()
	type result struct {
		rep rollout.Report
		err error
	}
	done := make(chan result, 1)
	go func() {
		rep, err := rollout.Run(t.Context(), f, rollout.Apply{}, targets(), opts)
		done <- result{rep, err}
	}()
	select {
	case r := <-done:
		return r.rep, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("the rollout hangs on a read that never answers")

		return nil, nil
	}
}

func TestHungReadInAWaitStopsAtTheWaitTimeout(t *testing.T) {
	f := healthyCluster()
	var applied atomic.Bool
	f.OnCall = func(_ *clustertest.Fake, c clustertest.Call) {
		if c.Method == "Apply" && c.Node == "cp-1" {
			applied.Store(true)
		}
	}
	f.Hang = func(c clustertest.Call) bool { return applied.Load() && c.Method == "NodeReady" && c.Node == "cp-1" }
	opts := options(&bytes.Buffer{})
	opts.Timeouts.Step = time.Hour

	rep, err := runGuarded(t, f, opts)

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != "cp-1" || te.Waiting != "node Ready" {
		t.Fatalf("want the node Ready wait on cp-1 to time out, got %v", err)
	}
	if touched(f.Calls(), "cp-2") || touched(f.Calls(), "w-1") {
		t.Error("a later node was touched")
	}
	if rep[1].State != rollout.Untouched {
		t.Errorf("cp-2 state %s", rep[1])
	}
}

func TestHungReadOutsideAWaitStopsAfterTheStepTimeout(t *testing.T) {
	cases := map[string]struct {
		hang  func(c clustertest.Call) bool
		setup func(f *clustertest.Fake)
	}{
		"pod baseline": {hang: func(c clustertest.Call) bool { return c.Method == "Pods" && c.Node == "" }},
		"decide":       {hang: func(c clustertest.Call) bool { return c.Method == "DryRunApply" && c.Node == "cp-1" }},
		"boot ID":      {hang: func(c clustertest.Call) bool { return c.Method == "BootID" && c.Node == "cp-1" }},
		"drain pods":   {hang: func(c clustertest.Call) bool { return c.Method == "Pods" && c.Node == "cp-1" }},
		"cordon state": {
			hang:  func(c clustertest.Call) bool { return c.Method == "NodeCordoned" && c.Node == "cp-1" },
			setup: func(f *clustertest.Fake) { f.DryRuns["cp-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot} },
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := healthyCluster()
			if tc.setup != nil {
				tc.setup(f)
			}
			f.Hang = tc.hang
			opts := options(&bytes.Buffer{})
			opts.Timeouts.Step = 50 * time.Millisecond

			_, err := runGuarded(t, f, opts)

			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("want the read to time out, got %v", err)
			}
			if slices.Contains(nodesOf(f.Calls(), "Apply"), "cp-1") || touched(f.Calls(), "cp-2") {
				t.Error("the rollout went on after a read timed out")
			}
		})
	}
}
