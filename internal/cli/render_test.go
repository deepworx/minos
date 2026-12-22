package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/bundle/bundletest"
	"github.com/deepworx/minos/internal/cli"
)

const fixtureIdentity = `nodes:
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
`

const fixtureData = `clusterName: fx
talosVersion: v1.13.12
kubernetesVersion: v1.35.5
clusterEndpoint: fx-k8s.example.com
clusterDomain: fx.example.com
podSubnets: [10.244.0.0/16]
serviceSubnets: [10.96.0.0/12]
`

// writeRoot writes a repo root with one fixture cluster "fx" whose secrets
// bundle is encrypted for a fresh test age key.
func writeRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "cluster", "fx")
	files := map[string]string{
		"minos.yaml":               fixtureIdentity,
		"schematic.yaml":           "customization: {}\n",
		"data.yaml":                fixtureData,
		"patches/all/install.yaml": "machine:\n  install:\n    disk: /dev/sda\n",
	}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := bundle.NewThrowaway()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := yaml.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	bundletest.WriteEncrypted(t, filepath.Join(dir, "talsecret.sops.yaml"), plain)

	return root
}

func run(t *testing.T, args ...string) error {
	t.Helper()
	cmd := cli.NewRootCommand("test")
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(args)

	return cmd.Execute()
}

func TestRenderWritesOwnerOnlyConfigs(t *testing.T) {
	root := writeRoot(t)
	out := filepath.Join(t.TempDir(), "rendered")

	if err := run(t, "render", "--root", root, "--yes", "--out", out); err != nil {
		t.Fatal(err)
	}

	for _, node := range []string{"fx-cp-1", "fx-worker-1"} {
		info, err := os.Stat(filepath.Join(out, "fx", node+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, want 0600", node, info.Mode().Perm())
		}
	}
	info, err := os.Stat(filepath.Join(out, "fx"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("output dir mode = %v, want 0700", info.Mode().Perm())
	}
}

func TestRenderTightensExistingFilePermissions(t *testing.T) {
	root := writeRoot(t)
	out := t.TempDir()
	stale := filepath.Join(out, "fx", "fx-cp-1.yaml")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := run(t, "render", "--root", root, "--yes", "--out", out); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(stale)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestRenderNodesFlagLimitsTheRender(t *testing.T) {
	root := writeRoot(t)
	out := t.TempDir()

	if err := run(t, "render", "--root", root, "--yes", "--out", out, "--nodes", "fx-worker-1"); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(filepath.Join(out, "fx"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "fx-worker-1.yaml" {
		t.Errorf("want only fx-worker-1.yaml, got %v", entries)
	}

	err = run(t, "render", "--root", root, "--yes", "--out", out, "--nodes", "fx-worker-1,fx-nope")
	if err == nil || !strings.Contains(err.Error(), "fx-nope") {
		t.Errorf("want error naming the unknown node, got %v", err)
	}
}

func TestRenderRefusesPlaintextSecrets(t *testing.T) {
	root := writeRoot(t)
	secrets := filepath.Join(root, "cluster", "fx", "talsecret.sops.yaml")
	b, err := bundle.NewThrowaway()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := yaml.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secrets, plain, 0o600); err != nil {
		t.Fatal(err)
	}

	err = run(t, "render", "--root", root, "--yes", "--out", t.TempDir())

	if err == nil || !strings.Contains(err.Error(), "not SOPS-encrypted") {
		t.Fatalf("want plaintext refusal, got %v", err)
	}
}

func TestDefaultRenderOutputIsGitignored(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	path := filepath.Join(cli.DefaultRenderDir, "prod", "cp-1.yaml")
	cmd := exec.Command("git", "check-ignore", "-q", path)
	cmd.Dir = filepath.Join("..", "..")

	if err := cmd.Run(); err != nil {
		t.Errorf("%s is not gitignored: %v", path, err)
	}
}
