package plan_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/plan"
	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

// schematicID is the Image Factory ID of the fixture's empty schematic.
const schematicID = "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba"

var fixture = map[string]string{
	"minos.yaml": `nodes:
  - hostname: fx-cp-1
    address: 192.0.2.1
    role: controlplane
    machineUUID: 00000000-0000-0000-0000-000000000001
  - hostname: fx-worker-1
    address: 192.0.2.2
    role: worker
    machineUUID: 00000000-0000-0000-0000-000000000002
installer:
  secureBoot: true
`,
	"schematic.yaml": "customization: {}\n",
	"data.yaml": `clusterName: fx
talosVersion: v1.13.12
kubernetesVersion: v1.35.5
clusterEndpoint: fx-k8s.example.com
clusterDomain: fx.example.com
podSubnets: [10.244.0.0/16]
serviceSubnets: [10.96.0.0/12]
`,
	"patches/all/install.yaml": "machine:\n  install:\n    disk: /dev/sda\n",
}

func loadFixture(t *testing.T) (*state.Cluster, *secrets.Bundle) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range fixture {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, err := state.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bundle.NewThrowaway()
	if err != nil {
		t.Fatal(err)
	}

	return c, b
}

var upToDate = cluster.Installer{Version: "v1.13.12", SchematicID: schematicID}

func fakeCluster() *clustertest.Fake {
	return &clustertest.Fake{
		DryRuns: map[string]cluster.ApplyResult{
			"fx-cp-1":     {Mode: cluster.ModeReboot, Changed: true, Diff: "-  disk: /dev/sdb\n+  disk: /dev/sda\n"},
			"fx-worker-1": {Mode: cluster.ModeNoReboot},
		},
		Installers: map[string]cluster.Installer{
			"fx-cp-1":     upToDate,
			"fx-worker-1": upToDate,
		},
		KubeVersions: liveKubernetes("v1.35.5"),
	}
}

// liveKubernetes is a cluster whose nodes' active configs all set version.
func liveKubernetes(version string) map[string]cluster.KubernetesVersions {
	return map[string]cluster.KubernetesVersions{
		"fx-cp-1": {
			"kubelet": version, "kube-apiserver": version,
			"kube-controller-manager": version, "kube-scheduler": version,
		},
		"fx-worker-1": {"kubelet": version},
	}
}

func TestPlanDryRunsEachNodesRenderedConfig(t *testing.T) {
	c, b := loadFixture(t)
	fake := fakeCluster()

	if _, err := plan.Make(context.Background(), fake, c, b, plan.Options{}); err != nil {
		t.Fatal(err)
	}

	rendered, err := render.Render(c, b, render.Options{})
	if err != nil {
		t.Fatal(err)
	}
	dryRuns := map[string][]byte{}
	for _, call := range fake.Calls() {
		if call.Method == "DryRunApply" {
			dryRuns[call.Node] = call.Config
		}
	}
	for _, r := range rendered {
		if !bytes.Equal(dryRuns[r.Node.Hostname], r.Bytes) {
			t.Errorf("%s: dry run did not get the rendered config", r.Node.Hostname)
		}
	}
	if len(dryRuns) != len(rendered) {
		t.Errorf("dry runs on %d nodes, want %d", len(dryRuns), len(rendered))
	}
}

func TestPlanShowsDiffAndApplyModePerNode(t *testing.T) {
	c, b := loadFixture(t)

	plans, err := plan.Make(context.Background(), fakeCluster(), c, b, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.Print(&out, plans)

	got := out.String()
	for _, want := range []string{
		"fx-cp-1 (192.0.2.1)",
		"config: changes, apply needs a reboot",
		"+  disk: /dev/sda",
		"fx-worker-1 (192.0.2.2)",
		"config: no changes",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

func TestPlanShowsLiveApplyMode(t *testing.T) {
	c, b := loadFixture(t)
	fake := fakeCluster()
	fake.DryRuns["fx-worker-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot, Changed: true, Diff: "+x\n"}

	plans, err := plan.Make(context.Background(), fake, c, b, plan.Options{Nodes: []string{"fx-worker-1"}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.Print(&out, plans)

	if !strings.Contains(out.String(), "config: changes, apply needs no reboot") {
		t.Errorf("want live apply mode, got:\n%s", out.String())
	}
}

func TestPlanShowsWhetherAnUpgradeIsNeeded(t *testing.T) {
	tests := []struct {
		name    string
		running cluster.Installer
		want    string
	}{
		{"up to date", upToDate, "upgrade: not needed (v1.13.12, schematic " + schematicID + ")"},
		{"older version", cluster.Installer{Version: "v1.13.11", SchematicID: schematicID}, "upgrade: needed, v1.13.11 → v1.13.12"},
		{"other schematic", cluster.Installer{Version: "v1.13.12", SchematicID: "0000"}, "upgrade: needed, schematic 0000 → " + schematicID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, b := loadFixture(t)
			fake := fakeCluster()
			fake.Installers["fx-cp-1"] = tt.running

			plans, err := plan.Make(context.Background(), fake, c, b, plan.Options{Nodes: []string{"fx-cp-1"}})
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			plan.Print(&out, plans)

			if !strings.Contains(out.String(), tt.want) {
				t.Errorf("want %q, got:\n%s", tt.want, out.String())
			}
			if got, want := plans[0].UpgradeNeeded(), tt.running != upToDate; got != want {
				t.Errorf("UpgradeNeeded = %v, want %v", got, want)
			}
		})
	}
}

func TestNodesOptionLimitsThePlan(t *testing.T) {
	c, b := loadFixture(t)
	fake := fakeCluster()

	plans, err := plan.Make(context.Background(), fake, c, b, plan.Options{Nodes: []string{"fx-worker-1"}})
	if err != nil {
		t.Fatal(err)
	}

	if len(plans) != 1 || plans[0].Node.Hostname != "fx-worker-1" {
		t.Errorf("want a plan for fx-worker-1 only, got %v", plans)
	}
	for _, call := range fake.Calls() {
		if call.Node != "fx-worker-1" {
			t.Errorf("plan contacted %s: %s", call.Node, call.Method)
		}
	}

	if _, err := plan.Make(context.Background(), fake, c, b, plan.Options{Nodes: []string{"fx-nope"}}); err == nil || !strings.Contains(err.Error(), "fx-nope") {
		t.Errorf("want error naming the unknown node, got %v", err)
	}
}

func TestPlanOnlyReadsFromTheCluster(t *testing.T) {
	c, b := loadFixture(t)
	fake := fakeCluster()

	if _, err := plan.Make(context.Background(), fake, c, b, plan.Options{}); err != nil {
		t.Fatal(err)
	}

	for _, call := range fake.Calls() {
		if !slices.Contains([]string{"DryRunApply", "RunningInstaller", "KubernetesVersions"}, call.Method) {
			t.Errorf("unexpected call %s on %s", call.Method, call.Node)
		}
	}
}

func TestUnreachableNodeIsReportedAndOthersArePlanned(t *testing.T) {
	c, b := loadFixture(t)
	fake := fakeCluster()
	fake.Errs = map[string]error{"fx-cp-1": errors.New("connection refused")}

	plans, err := plan.Make(context.Background(), fake, c, b, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.Print(&out, plans)

	if plans[0].Err == nil || plans[1].Err != nil {
		t.Errorf("want an error on fx-cp-1 only, got %v / %v", plans[0].Err, plans[1].Err)
	}
	if !strings.Contains(out.String(), "error: ") || !strings.Contains(out.String(), "connection refused") {
		t.Errorf("output lacks the node error:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "config: no changes") {
		t.Errorf("fx-worker-1 not planned:\n%s", out.String())
	}
}

func TestPlanReportsAKubernetesVersionChangeAndPointsToUpgradeK8s(t *testing.T) {
	c, b := loadFixture(t)
	fake := fakeCluster()
	fake.KubeVersions = liveKubernetes("v1.34.2")
	fake.KubeVersions["fx-cp-1"]["kube-scheduler"] = "v1.35.5"

	plans, err := plan.Make(context.Background(), fake, c, b, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.Print(&out, plans)

	for _, want := range []string{
		"kubernetes: changes kubelet v1.34.2 → v1.35.5, kube-apiserver v1.34.2 → v1.35.5, kube-controller-manager v1.34.2 → v1.35.5;",
		"kubernetes: changes kubelet v1.34.2 → v1.35.5;",
		"apply refuses it, run minos upgrade-k8s",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "kube-scheduler v") {
		t.Errorf("output reports the unchanged kube-scheduler:\n%s", out.String())
	}
}

func TestPlanReportsNoKubernetesChangeWhenTheLiveVersionIsDeclared(t *testing.T) {
	c, b := loadFixture(t)

	plans, err := plan.Make(context.Background(), fakeCluster(), c, b, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	plan.Print(&out, plans)

	for _, p := range plans {
		if len(p.Kubernetes) > 0 {
			t.Errorf("%s: Kubernetes changes %v", p.Node.Hostname, p.Kubernetes)
		}
	}
	if strings.Contains(out.String(), "upgrade-k8s") {
		t.Errorf("output points to upgrade-k8s:\n%s", out.String())
	}
}
