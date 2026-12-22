package render_test

import (
	"testing"

	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

func renderFixture(t *testing.T, overrides map[string]string, opts render.Options) ([]render.NodeConfig, error) {
	t.Helper()
	cluster, err := state.Load(writeFixture(t, overrides))
	if err != nil {
		t.Fatalf("load state: %v", err)
	}

	return render.Render(cluster, testBundle(t), opts)
}

func mustRender(t *testing.T, overrides map[string]string) []render.NodeConfig {
	t.Helper()
	cfgs, err := renderFixture(t, overrides, render.Options{})
	if err != nil {
		t.Fatalf("render: %v", err)
	}

	return cfgs
}

func byHostname(t *testing.T, cfgs []render.NodeConfig, hostname string) render.NodeConfig {
	t.Helper()
	for _, c := range cfgs {
		if c.Node.Hostname == hostname {
			return c
		}
	}
	t.Fatalf("no config for %s", hostname)

	return render.NodeConfig{}
}

func TestRendersOneConfigPerDeclaredNode(t *testing.T) {
	cfgs := mustRender(t, nil)

	if len(cfgs) != 2 {
		t.Fatalf("want 2 configs, got %d", len(cfgs))
	}
	cp := byHostname(t, cfgs, "fx-cp-1")
	if got := cp.Config.Machine().Type().String(); got != "controlplane" {
		t.Errorf("fx-cp-1 type = %s, want controlplane", got)
	}
	w := byHostname(t, cfgs, "fx-worker-1")
	if got := w.Config.Machine().Type().String(); got != "worker" {
		t.Errorf("fx-worker-1 type = %s, want worker", got)
	}
	if len(cp.Bytes) == 0 || len(w.Bytes) == 0 {
		t.Error("want encoded bytes for every node")
	}
}
