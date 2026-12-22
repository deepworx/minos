package render_test

import (
	"maps"
	"testing"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/render"
)

func TestKubernetesVersionsFollowTheDeclaredVersion(t *testing.T) {
	for _, talos := range []string{"v1.13.12", "v1.14.8"} {
		t.Run(talos, func(t *testing.T) {
			cfgs := mustRender(t, versionOverrides(talos, "v1.36.8"))

			cp := render.KubernetesVersions(byHostname(t, cfgs, "fx-cp-1").Config)
			want := cluster.KubernetesVersions{
				"kubelet": "v1.36.8", "kube-apiserver": "v1.36.8",
				"kube-controller-manager": "v1.36.8", "kube-scheduler": "v1.36.8",
			}
			if !maps.Equal(cp, want) {
				t.Errorf("control plane: %v, want %v", cp, want)
			}
			w := render.KubernetesVersions(byHostname(t, cfgs, "fx-worker-1").Config)
			if want := (cluster.KubernetesVersions{"kubelet": "v1.36.8"}); !maps.Equal(w, want) {
				t.Errorf("worker: %v, want %v", w, want)
			}
		})
	}
}
