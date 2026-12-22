package state_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/state"
)

const node = `  - hostname: n1
    address: 192.0.2.1
    role: worker
    machineUUID: 00000000-0000-0000-0000-000000000001
`

const data = `clusterName: fx
talosVersion: v1.13.12
kubernetesVersion: v1.35.5
clusterEndpoint: fx.example.com
clusterDomain: fx.local
podSubnets: [10.244.0.0/16]
serviceSubnets: [10.96.0.0/12]
`

func load(t *testing.T, identity, dataFile string) error {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		state.IdentityFile:  identity,
		state.DataFile:      dataFile,
		state.SchematicFile: "customization: {}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := state.Load(dir)

	return err
}

func TestLoadAcceptsAValidState(t *testing.T) {
	if err := load(t, "nodes:\n"+node, data); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsInvalidState(t *testing.T) {
	cases := map[string]struct{ identity, data, want string }{
		"duplicate hostname":     {"nodes:\n" + node + node, data, "declared twice"},
		"duplicate machine UUID": {"nodes:\n" + node + strings.Replace(node, "n1", "n2", 1), data, "machineUUID 00000000-0000-0000-0000-000000000001 also"},
		"unknown role":           {"nodes:\n" + strings.Replace(node, "worker", "master", 1), data, "role"},
		"bad machine UUID":       {"nodes:\n" + strings.Replace(node, "00000000-0000-0000-0000-000000000001", "0A1B2C3D4E5F", 1), data, "machineUUID"},
		"bad address":            {"nodes:\n" + strings.Replace(node, "192.0.2.1", "nope", 1), data, "address"},
		"unknown field":          {"nodes:\n" + node + "    ip: 192.0.2.1\n", data, "ip"},
		"no nodes":               {"nodes: []\n", data, "no nodes"},
		"missing version":        {"nodes:\n" + node, strings.Replace(data, "talosVersion: v1.13.12\n", "", 1), "talosVersion"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := load(t, tc.identity, tc.data)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}
