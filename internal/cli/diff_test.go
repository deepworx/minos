package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/cli"
)

// writePlainBundle writes a throwaway bundle in plaintext, the way CI hands
// one to minos.
func writePlainBundle(t *testing.T) string {
	t.Helper()
	b, err := bundle.NewThrowaway()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := yaml.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bundle.yaml")
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func runOutput(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := cli.NewRootCommand("test")
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

// renderFixture renders the fixture root with a plaintext throwaway bundle
// into a temp dir and returns that dir.
func renderFixture(t *testing.T) string {
	t.Helper()
	out := t.TempDir()
	if err := run(t, "render", "--root", writeRoot(t), "--yes", "--out", out, "--secrets-plaintext", writePlainBundle(t)); err != nil {
		t.Fatal(err)
	}

	return out
}

func TestRenderWithPlaintextBundleNeedsTheExplicitFlag(t *testing.T) {
	out := renderFixture(t)

	if _, err := os.Stat(filepath.Join(out, "fx", "fx-worker-1.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestDiffShowsPerNodeChangesWithoutFailing(t *testing.T) {
	base := renderFixture(t)
	head := t.TempDir()
	if err := os.CopyFS(head, os.DirFS(base)); err != nil {
		t.Fatal(err)
	}
	diverge(t, filepath.Join(head, "fx", "fx-cp-1.yaml"), "disk: /dev/sda", "disk: /dev/sdb")

	out, err := runOutput(t, "diff", base, head)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"fx/fx-cp-1", `v1alpha1/machine/install/disk: "/dev/sda" -> "/dev/sdb"`} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "fx-worker-1") {
		t.Errorf("unchanged node listed:\n%s", out)
	}
}

func diverge(t *testing.T, path, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(from)) {
		t.Fatalf("%s does not contain %q", path, from)
	}
	if err := os.WriteFile(path, bytes.Replace(raw, []byte(from), []byte(to), 1), 0o600); err != nil {
		t.Fatal(err)
	}
}
