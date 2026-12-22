package cli_test

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"

	"github.com/deepworx/minos/internal/bundle"
)

func TestTalosconfigWritesAShortLivedAdminConfig(t *testing.T) {
	root := writeRoot(t)
	path := filepath.Join(t.TempDir(), "talosconfig")

	if err := run(t, "talosconfig", "fx", "--yes", "--root", root, "--out", path); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	cfg, err := clientconfig.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Context != "fx" {
		t.Errorf("context = %q, want fx", cfg.Context)
	}
	ctx := cfg.Contexts["fx"]
	if ctx == nil {
		t.Fatal("no context fx")
	}
	if !slices.Equal(ctx.Endpoints, []string{"192.0.2.1"}) {
		t.Errorf("endpoints = %v, want the control plane only", ctx.Endpoints)
	}
	if !slices.Equal(ctx.Nodes, []string{"192.0.2.1", "192.0.2.2"}) {
		t.Errorf("nodes = %v, want every node", ctx.Nodes)
	}

	b, err := bundle.Load(filepath.Join(root, "cluster", "fx", "talsecret.sops.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ca := parseCert(t, b.Certs.OS.Crt)
	if got := decodeBase64PEM(t, ctx.CA); string(got) != string(b.Certs.OS.Crt) {
		t.Error("CA is not the bundle's OS CA")
	}
	crt := parseCert(t, decodeBase64PEM(t, ctx.Crt))
	if err := crt.CheckSignatureFrom(ca); err != nil {
		t.Errorf("client cert not signed by the OS CA: %v", err)
	}
	if !slices.Equal(crt.Subject.Organization, []string{"os:admin"}) {
		t.Errorf("organization = %v, want os:admin", crt.Subject.Organization)
	}
	if ttl := time.Until(crt.NotAfter); ttl < 7*time.Hour+50*time.Minute || ttl > 8*time.Hour {
		t.Errorf("cert expires in %v, want 8h", ttl)
	}
	if crt.NotBefore.After(time.Now()) {
		t.Errorf("cert not yet valid: NotBefore %v", crt.NotBefore)
	}
}

func TestTalosconfigDefaultsToTheGitignoredRenderDir(t *testing.T) {
	root := writeRoot(t)

	if err := run(t, "talosconfig", "fx", "--root", root); err != nil {
		t.Fatal(err)
	}

	if _, err := clientconfig.Open(filepath.Join(root, "rendered", "fx", "talosconfig")); err != nil {
		t.Fatal(err)
	}
}

func TestTalosconfigRefusesAnUnknownCluster(t *testing.T) {
	root := writeRoot(t)

	if err := run(t, "talosconfig", "nope", "--yes", "--root", root, "--out", filepath.Join(t.TempDir(), "tc")); err == nil {
		t.Fatal("want an error for an unknown cluster")
	}
}

func decodeBase64PEM(t *testing.T, s string) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}

	return raw
}

func parseCert(t *testing.T, pemBytes []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		t.Fatal("no PEM block")
	}
	crt, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	return crt
}
