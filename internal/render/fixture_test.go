package render_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"

	"github.com/deepworx/minos/internal/bundle"
)

var (
	throwawayOnce   sync.Once
	throwawayBundle *secrets.Bundle
	throwawayErr    error
)

// testBundle returns one throwaway secrets bundle shared by all tests.
func testBundle(t *testing.T) *secrets.Bundle {
	t.Helper()
	throwawayOnce.Do(func() { throwawayBundle, throwawayErr = bundle.NewThrowaway() })
	if throwawayErr != nil {
		t.Fatalf("throwaway bundle: %v", throwawayErr)
	}

	return throwawayBundle
}

// baseFixture is a minimal valid cluster state: one control plane, one worker.
var baseFixture = map[string]string{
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
	"schematic.yaml": `customization:
  extraKernelArgs:
    - talos.logging.kernel=udp://127.0.0.1:6050/
`,
	"data.yaml": `clusterName: fx
talosVersion: v1.13.12
kubernetesVersion: v1.35.5
clusterEndpoint: fx-k8s.example.com
clusterDomain: fx.example.com
podSubnets:
  - 10.244.0.0/16
  - fd00:10:244::/56
serviceSubnets:
  - 10.96.0.0/12
  - fd00:10:96::/108
`,
	"patches/all/cni.yaml": `cluster:
  network:
    cni:
      name: none
`,
	"patches/all/install.yaml": `machine:
  install:
    disk: /dev/sda
`,
}

// writeFixture writes baseFixture with overrides into a temp dir and returns it.
// An empty override value removes the file.
func writeFixture(t *testing.T, overrides map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{}
	for k, v := range baseFixture {
		files[k] = v
	}
	for k, v := range overrides {
		if v == "" {
			delete(files, k)
			continue
		}
		files[k] = v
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

	return dir
}

// versionOverrides declares other versions than baseFixture. The 1.14
// contract moves .cluster.network into a KubeNetworkConfig document, which
// the fixture's v1alpha1 CNI patch collides with.
func versionOverrides(talos, kubernetes string) map[string]string {
	overrides := map[string]string{
		"data.yaml": strings.NewReplacer("v1.13.12", talos, "v1.35.5", kubernetes).Replace(baseFixture["data.yaml"]),
	}
	if strings.HasPrefix(talos, "v1.14.") {
		overrides["patches/all/cni.yaml"] = ""
	}

	return overrides
}
