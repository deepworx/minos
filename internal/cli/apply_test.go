package cli_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepworx/minos/internal/cli"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
)

func healthyFx() *clustertest.Fake {
	return &clustertest.Fake{
		DryRuns: map[string]cluster.ApplyResult{
			"fx-cp-1":     {Mode: cluster.ModeReboot, Changed: true},
			"fx-worker-1": {Mode: cluster.ModeNoReboot, Changed: true},
		},
		BootIDs:   map[string]string{"fx-cp-1": "a", "fx-worker-1": "b"},
		Ready:     map[string]bool{"fx-cp-1": true, "fx-worker-1": true},
		APIServer: map[string]bool{"fx-cp-1": true},
		StaticPodList: map[string][]cluster.StaticPod{"fx-cp-1": {
			{Name: "kube-apiserver", Rendered: "1", Running: "1", Ready: true},
		}},
		Etcd:         cluster.EtcdHealth{Members: []cluster.EtcdMember{{Hostname: "fx-cp-1", LeaderID: 1}}},
		KubeVersions: liveKubernetes("v1.35.5"),
	}
}

// liveKubernetes is an fx cluster whose nodes' active configs all set
// version.
func liveKubernetes(version string) map[string]cluster.KubernetesVersions {
	return map[string]cluster.KubernetesVersions{
		"fx-cp-1": {
			"kubelet": version, "kube-apiserver": version,
			"kube-controller-manager": version, "kube-scheduler": version,
		},
		"fx-worker-1": {"kubelet": version},
	}
}

func runApply(t *testing.T, fake *clustertest.Fake, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	timeouts := rollout.Timeouts{
		Poll: time.Millisecond, Step: time.Second, Drain: 50 * time.Millisecond, Reboot: 50 * time.Millisecond,
		NodeReady: 50 * time.Millisecond, ControlPlane: 50 * time.Millisecond, Pods: 50 * time.Millisecond,
	}
	cmd := cli.NewApplyCommand(fake, timeouts)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

func applied(fake *clustertest.Fake) []string {
	var nodes []string
	for _, c := range fake.Calls() {
		if c.Method == "Apply" {
			nodes = append(nodes, c.Node)
		}
	}

	return nodes
}

func TestApplyAsksBeforeEachNodeAndStopsOnNo(t *testing.T) {
	root := writeRoot(t)
	fake := healthyFx()

	out, err := runApply(t, fake, "y\nn\n", "fx", "--root", root)

	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("want a declined error, got %v", err)
	}
	for _, want := range []string{"apply to fx-cp-1? [y/N]", "apply to fx-worker-1? [y/N]", "fx-cp-1", "done", "fx-worker-1          untouched"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if got := applied(fake); !slices.Equal(got, []string{"fx-cp-1"}) {
		t.Errorf("applied %v", got)
	}
}

func TestApplyYesSkipsThePrompt(t *testing.T) {
	root := writeRoot(t)
	fake := healthyFx()

	out, err := runApply(t, fake, "", "fx", "--root", root, "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	if strings.Contains(out, "[y/N]") {
		t.Errorf("prompted despite --yes:\n%s", out)
	}
	if got := applied(fake); !slices.Equal(got, []string{"fx-cp-1", "fx-worker-1"}) {
		t.Errorf("applied %v", got)
	}
}

func TestApplyNodesFlagLimitsTheRollout(t *testing.T) {
	root := writeRoot(t)
	fake := healthyFx()

	out, err := runApply(t, fake, "", "fx", "--root", root, "--yes", "--nodes", "fx-worker-1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	for _, c := range fake.Calls() {
		if c.Node == "fx-cp-1" {
			t.Errorf("rollout touched fx-cp-1: %s", c.Method)
		}
	}
	if got := applied(fake); !slices.Equal(got, []string{"fx-worker-1"}) {
		t.Errorf("applied %v", got)
	}
}

func TestApplyDrainsLiveAppliesOnlyWithForceDrain(t *testing.T) {
	cordoned := func(fake *clustertest.Fake) []string {
		var nodes []string
		for _, c := range fake.Calls() {
			if c.Method == "Cordon" {
				nodes = append(nodes, c.Node)
			}
		}

		return nodes
	}
	root := writeRoot(t)

	fake := healthyFx()
	if out, err := runApply(t, fake, "", "fx", "--root", root, "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := cordoned(fake); !slices.Equal(got, []string{"fx-cp-1"}) {
		t.Errorf("without --force-drain cordoned %v, want only the reboot-mode node", got)
	}

	fake = healthyFx()
	if out, err := runApply(t, fake, "", "fx", "--root", root, "--yes", "--force-drain"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := cordoned(fake); !slices.Equal(got, []string{"fx-cp-1", "fx-worker-1"}) {
		t.Errorf("with --force-drain cordoned %v, want both nodes", got)
	}
}

func TestApplyHelpRecordsTheTimeouts(t *testing.T) {
	var out bytes.Buffer
	cmd := cli.NewRootCommand("dev")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"apply", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"reboot (boot ID change)         15m0s", "no newly unready pods           15m0s", "--yes", "--nodes",
		"--force-drain", "first retry after 5s, doubling up to 2m0s, giving up after 10m0s", "run minos upgrade-k8s",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, out.String())
		}
	}
}

func TestApplyRefusesAKubernetesVersionChangeAndNamesUpgradeK8s(t *testing.T) {
	root := writeRoot(t)
	fake := healthyFx()
	fake.KubeVersions["fx-worker-1"]["kubelet"] = "v1.34.2"

	out, err := runApply(t, fake, "", "fx", "--root", root, "--yes")

	if err == nil || !strings.Contains(err.Error(), "fx-worker-1") || !strings.Contains(err.Error(), "kubelet v1.34.2 → v1.35.5") ||
		!strings.Contains(err.Error(), "minos upgrade-k8s fx") {
		t.Fatalf("want a refusal naming the node, the change and minos upgrade-k8s fx, got %v\n%s", err, out)
	}
	for _, c := range fake.Calls() {
		if c.Method != "KubernetesVersions" {
			t.Errorf("apply called %s on %s before refusing", c.Method, c.Node)
		}
	}
}
