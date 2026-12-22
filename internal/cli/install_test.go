package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/cli"
)

const (
	fxCPUUID     = "00000000-0000-0000-0000-000000000001"
	fxWorkerUUID = "00000000-0000-0000-0000-000000000002"
)

func runWithInput(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := cli.NewRootCommand("test")
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

func TestInstallCopiesAreNamedByMachineUUIDAndOwnerOnly(t *testing.T) {
	root := writeRoot(t)
	dir := filepath.Join(t.TempDir(), "configs")

	if _, err := runWithInput(t, "", "install-copies", "--root", root, "--dir", dir, "--yes"); err != nil {
		t.Fatal(err)
	}

	want := []string{fxCPUUID + ".yaml", fxWorkerUUID + ".yaml"}
	if got := dirEntries(t, dir); !slices.Equal(got, want) {
		t.Fatalf("install copies = %v, want %v", got, want)
	}
	for _, name := range want {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, want 0600", name, info.Mode().Perm())
		}
	}

	rendered := t.TempDir()
	if err := run(t, "render", "--root", root, "--yes", "--out", rendered); err != nil {
		t.Fatal(err)
	}
	for uuid, hostname := range map[string]string{fxCPUUID: "fx-cp-1", fxWorkerUUID: "fx-worker-1"} {
		if !bytes.Equal(readFile(t, filepath.Join(dir, uuid+".yaml")), readFile(t, filepath.Join(rendered, "fx", hostname+".yaml"))) {
			t.Errorf("%s.yaml is not %s's rendered config", uuid, hostname)
		}
	}
}

func TestInstallCopiesNodesFlagLimitsTheWrite(t *testing.T) {
	root := writeRoot(t)
	dir := t.TempDir()

	if _, err := runWithInput(t, "", "install-copies", "--root", root, "--dir", dir, "--yes", "--nodes", "fx-worker-1"); err != nil {
		t.Fatal(err)
	}
	if got := dirEntries(t, dir); !slices.Equal(got, []string{fxWorkerUUID + ".yaml"}) {
		t.Fatalf("want only the worker's install copy, got %v", got)
	}

	_, err := runWithInput(t, "", "install-copies", "--root", root, "--dir", dir, "--yes", "--nodes", "fx-nope")
	if err == nil || !strings.Contains(err.Error(), "fx-nope") {
		t.Errorf("want error naming the unknown node, got %v", err)
	}
}

func TestInstallCopiesRequireADirectory(t *testing.T) {
	root := writeRoot(t)

	_, err := runWithInput(t, "", "install-copies", "--root", root, "--yes")

	if err == nil || !strings.Contains(err.Error(), "dir") {
		t.Fatalf("want error about the missing --dir, got %v", err)
	}
}

func TestInstallCopiesRefuseAMachineUUIDSharedAcrossClusters(t *testing.T) {
	root := writeRoot(t)
	if err := os.CopyFS(filepath.Join(root, "cluster", "fy"), os.DirFS(filepath.Join(root, "cluster", "fx"))); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()

	_, err := runWithInput(t, "", "install-copies", "--root", root, "--dir", dir, "--yes")

	if err == nil || !strings.Contains(err.Error(), fxCPUUID) {
		t.Fatalf("want error naming the shared machine UUID, got %v", err)
	}
	if got := dirEntries(t, dir); len(got) != 0 {
		t.Fatalf("refused, yet wrote %v", got)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return b
}
