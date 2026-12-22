package cli_test

import (
	"bytes"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/cli"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
)

func fakeFx() *clustertest.Fake {
	running := cluster.Installer{Version: "v1.13.11", SchematicID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba"}

	return &clustertest.Fake{
		DryRuns: map[string]cluster.ApplyResult{
			"fx-cp-1":     {Mode: cluster.ModeReboot, Changed: true, Diff: "+changed\n"},
			"fx-worker-1": {Mode: cluster.ModeNoReboot},
		},
		Installers:   map[string]cluster.Installer{"fx-cp-1": running, "fx-worker-1": running},
		KubeVersions: liveKubernetes("v1.35.5"),
	}
}

func runPlan(t *testing.T, fake *clustertest.Fake, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := cli.NewPlanCommand(fake)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

func listFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		files = append(files, path)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

func TestPlanPrintsEveryNodeAndWritesNoFile(t *testing.T) {
	root := writeRoot(t)
	before := listFiles(t, root)

	out, err := runPlan(t, fakeFx(), "fx", "--root", root)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"fx-cp-1", "apply needs a reboot", "+changed", "fx-worker-1", "no changes", "upgrade: needed, v1.13.11 → v1.13.12"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if after := listFiles(t, root); !slices.Equal(before, after) {
		t.Errorf("plan wrote files: before %v, after %v", before, after)
	}
}

func TestPlanNodesFlagLimitsThePlan(t *testing.T) {
	root := writeRoot(t)
	fake := fakeFx()

	out, err := runPlan(t, fake, "fx", "--root", root, "--nodes", "fx-worker-1")
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(out, "fx-cp-1") {
		t.Errorf("plan shows fx-cp-1:\n%s", out)
	}
	for _, call := range fake.Calls() {
		if call.Node != "fx-worker-1" {
			t.Errorf("plan contacted %s", call.Node)
		}
	}
}

func TestPlanFailsWhenANodeCannotBePlanned(t *testing.T) {
	root := writeRoot(t)
	fake := fakeFx()
	fake.Errs = map[string]error{"fx-worker-1": errors.New("connection refused")}

	out, err := runPlan(t, fake, "fx", "--root", root)

	if err == nil || !strings.Contains(err.Error(), "1 of 2 nodes") {
		t.Errorf("want an error counting the failed node, got %v", err)
	}
	if !strings.Contains(out, "apply needs a reboot") {
		t.Errorf("other node not planned:\n%s", out)
	}
}
