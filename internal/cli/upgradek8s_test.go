package cli_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepworx/minos/internal/cli"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
)

func runUpgradeK8s(t *testing.T, fake *clustertest.Fake, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	timeouts := rollout.Timeouts{
		Poll: time.Millisecond, Step: time.Second, ClusterChange: time.Second, NodeReady: 50 * time.Millisecond,
		ControlPlane: 50 * time.Millisecond, Pods: 50 * time.Millisecond,
	}
	cmd := cli.NewUpgradeK8sCommand(fake, timeouts)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

// fxOnOldKubernetes is the fx cluster, healthy, on Kubernetes v1.34.2,
// while its data.yaml declares v1.35.5.
func fxOnOldKubernetes() *clustertest.Fake {
	f := healthyFx()
	f.KubeVersions = liveKubernetes("v1.34.2")

	return f
}

func methods(fake *clustertest.Fake) []string {
	var ms []string
	for _, c := range fake.Calls() {
		ms = append(ms, c.Method)
	}

	return ms
}

func TestUpgradeK8sUpgradesToTheDeclaredVersionThenRunsTheGate(t *testing.T) {
	root := writeRoot(t)
	fake := fxOnOldKubernetes()

	out, err := runUpgradeK8s(t, fake, "", "fx", "--root", root, "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	calls := fake.Calls()
	upgrade := slices.IndexFunc(calls, func(c clustertest.Call) bool { return c.Method == "UpgradeKubernetes" })
	if upgrade < 0 || calls[upgrade].Version != "v1.35.5" || calls[upgrade].DryRun {
		t.Fatalf("want an upgrade to the declared v1.35.5, got %v", calls)
	}
	if calls[0].Method != "Pods" {
		t.Errorf("want the pod baseline before the upgrade, got %v", methods(fake))
	}
	after := methods(fake)[upgrade+1:]
	for _, want := range []string{"NodeReady", "StaticPods", "EtcdHealth", "APIServerReady", "Pods"} {
		if !slices.Contains(after, want) {
			t.Errorf("gate after the upgrade lacks %s: %v", want, after)
		}
	}
	for _, want := range []string{"fx-cp-1              done", "fx-worker-1          done"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestUpgradeK8sDryRunChangesNothing(t *testing.T) {
	root := writeRoot(t)
	fake := fxOnOldKubernetes()

	out, err := runUpgradeK8s(t, fake, "", "fx", "--root", root, "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	calls := fake.Calls()
	if len(calls) != 1 || calls[0].Method != "UpgradeKubernetes" || !calls[0].DryRun || calls[0].Version != "v1.35.5" {
		t.Errorf("want only a dry-run upgrade to v1.35.5, got %v", calls)
	}
	if fake.KubeVersions["fx-cp-1"]["kubelet"] != "v1.34.2" {
		t.Errorf("dry run changed the cluster: %v", fake.KubeVersions)
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("dry run asked for confirmation:\n%s", out)
	}
}

func TestUpgradeK8sAsksFirstAndStopsOnNo(t *testing.T) {
	root := writeRoot(t)
	fake := fxOnOldKubernetes()

	out, err := runUpgradeK8s(t, fake, "n\n", "fx", "--root", root)

	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("want a declined error, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "upgrade Kubernetes to v1.35.5 on fx? [y/N]") {
		t.Errorf("output lacks the prompt:\n%s", out)
	}
	if len(fake.Calls()) != 0 {
		t.Errorf("declined upgrade called %v", methods(fake))
	}
}

func TestApplyAfterUpgradeK8sRollsOutNormally(t *testing.T) {
	root := writeRoot(t)
	fake := fxOnOldKubernetes()
	if _, err := runApply(t, fake, "", "fx", "--root", root, "--yes"); err == nil {
		t.Fatal("want apply to refuse the Kubernetes version change")
	}

	if out, err := runUpgradeK8s(t, fake, "y\n", "fx", "--root", root); err != nil {
		t.Fatalf("upgrade-k8s: %v\n%s", err, out)
	}
	out, err := runApply(t, fake, "", "fx", "--root", root, "--yes")
	if err != nil {
		t.Fatalf("apply after upgrade-k8s: %v\n%s", err, out)
	}

	if got := applied(fake); !slices.Equal(got, []string{"fx-cp-1", "fx-worker-1"}) {
		t.Errorf("applied %v", got)
	}
}

func TestUpgradeK8sHelpRecordsTheFlags(t *testing.T) {
	var out bytes.Buffer
	cmd := cli.NewRootCommand("dev")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"upgrade-k8s", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"--dry-run", "--yes", "--root", "kubernetesVersion", "Kubernetes upgrade              1h0m0s"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, out.String())
		}
	}
	for _, unwanted := range []string{"--to", "--nodes"} {
		if strings.Contains(out.String(), unwanted) {
			t.Errorf("help offers %s:\n%s", unwanted, out.String())
		}
	}
}
