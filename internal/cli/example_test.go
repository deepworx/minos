package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExampleStateRenders keeps examples/basic a state tree that users can
// copy: every patch layer and the template must reach the rendered configs.
func TestExampleStateRenders(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "basic")
	out := t.TempDir()

	if err := run(t, "render", "--root", root, "--yes", "--out", out, "--secrets-plaintext", writePlainBundle(t)); err != nil {
		t.Fatal(err)
	}

	const (
		allPatch          = "disk: /dev/sda\n"
		allResolver       = "kind: ResolverConfig\nnameservers:\n    - address: 192.0.2.1\n"
		allTemplate       = "validSubnets:\n        - 192.0.2.0/24\n"
		controlPlanePatch = "kind: Layer2VIPConfig\nname: 192.0.2.10\n"
		workerPatch       = "kind: UserVolumeConfig\nname: local-storage\n"
	)
	tests := []struct {
		node    string
		want    []string
		notWant string
	}{
		{
			node: "cp-1",
			want: []string{
				allPatch,
				allResolver,
				allTemplate,
				controlPlanePatch,
				"hostname: cp-1\n",
				"example.com/zone: a\n",
				"address: 192.0.2.11/24\n",
			},
			notWant: workerPatch,
		},
		{
			node: "worker-1",
			want: []string{
				allPatch,
				allResolver,
				allTemplate,
				workerPatch,
				"hostname: worker-1\n",
				"example.com/zone: b\n",
				"address: 192.0.2.21/24\n",
			},
			notWant: controlPlanePatch,
		},
	}
	for _, tt := range tests {
		t.Run(tt.node, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(out, "prod", tt.node+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tt.want {
				if !strings.Contains(string(raw), want) {
					t.Errorf("config lacks %q", want)
				}
			}
			if strings.Contains(string(raw), tt.notWant) {
				t.Errorf("config has %q of the other role", tt.notWant)
			}
		})
	}
}
