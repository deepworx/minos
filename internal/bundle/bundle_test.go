package bundle_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/bundle/bundletest"
)

func throwawayYAML(t *testing.T) []byte {
	t.Helper()
	b, err := bundle.NewThrowaway()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := yaml.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}

	return plain
}

func TestLoadDecryptsAnEncryptedBundle(t *testing.T) {
	plain := throwawayYAML(t)
	path := filepath.Join(t.TempDir(), "talsecret.sops.yaml")
	bundletest.WriteEncrypted(t, path, plain)

	b, err := bundle.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want, err := bundle.Parse(plain)
	if err != nil {
		t.Fatal(err)
	}
	if b.Cluster.ID != want.Cluster.ID || string(b.Certs.OS.Key) != string(want.Certs.OS.Key) {
		t.Error("decrypted bundle differs from the encrypted one")
	}
}

func TestLoadRefusesAPlaintextBundle(t *testing.T) {
	bundletest.UseAgeKey(t)
	path := filepath.Join(t.TempDir(), "talsecret.sops.yaml")
	if err := os.WriteFile(path, throwawayYAML(t), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := bundle.Load(path)

	if err == nil || !strings.Contains(err.Error(), "not SOPS-encrypted") {
		t.Fatalf("want plaintext refusal, got %v", err)
	}
}

func TestLoadFailsWithoutAMatchingAgeKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "talsecret.sops.yaml")
	bundletest.WriteEncrypted(t, path, throwawayYAML(t))
	bundletest.UseAgeKey(t) // a different key than the one the file is encrypted for

	if _, err := bundle.Load(path); err == nil {
		t.Fatal("want error without the matching age key")
	}
}
