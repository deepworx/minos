package render_test

import (
	"fmt"
	"testing"

	coreconfig "github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configdiff"
	"github.com/siderolabs/talos/pkg/machinery/config/configloader"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/stdpatches"
	"github.com/siderolabs/talos/pkg/machinery/constants"

	"github.com/deepworx/minos/internal/state"
)

// upgradeTarget is the Kubernetes version the equivalence check upgrades to.
const upgradeTarget = "1.36.8"

// libraryPatch is one config patch the Talos upgrade library applies to a
// node, as pkg/cluster/kubernetes builds it.
type libraryPatch func(cfg coreconfig.Container) ([]byte, error)

// libraryPatches are the upgrade library's patches for one node, in the
// order it applies them: the static pod images and the kube-proxy image on
// control planes, then the kubelet image on every node.
func libraryPatches(role state.Role) []libraryPatch {
	image := func(name string) string { return fmt.Sprintf("%s:v%s", name, upgradeTarget) }
	kubelet := func(cfg coreconfig.Container) ([]byte, error) {
		return stdpatches.WithKubeletImage(stdpatches.GuessVersionContractKubelet(cfg), image(constants.KubeletImage))
	}
	if role != state.RoleControlPlane {
		return []libraryPatch{kubelet}
	}

	return []libraryPatch{
		func(cfg coreconfig.Container) ([]byte, error) {
			return stdpatches.WithKubeAPIServerImage(stdpatches.GuessVersionContractKubeAPIServer(cfg), image(constants.KubernetesAPIServerImage))
		},
		func(cfg coreconfig.Container) ([]byte, error) {
			return stdpatches.WithKubeControllerManagerImage(stdpatches.GuessVersionContractKubeControllerManager(cfg), image(constants.KubernetesControllerManagerImage))
		},
		func(cfg coreconfig.Container) ([]byte, error) {
			return stdpatches.WithKubeSchedulerImage(stdpatches.GuessVersionContractKubeScheduler(cfg), image(constants.KubernetesSchedulerImage))
		},
		func(cfg coreconfig.Container) ([]byte, error) {
			return stdpatches.WithKubeProxyImage(stdpatches.GuessVersionContractKubeProxy(cfg), image(constants.KubeProxyImage))
		},
		kubelet,
	}
}

// upgradeLikeTheLibrary applies the library's patches to a node config the
// way patchNodeConfig does: patch the active config, encode it with the
// encoder minos upgrade-k8s passes, and load it back as the node does.
func upgradeLikeTheLibrary(t *testing.T, raw []byte, role state.Role) coreconfig.Provider {
	t.Helper()
	cfg, err := configloader.NewFromBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range libraryPatches(role) {
		patch, err := stdpatches.PreparePatch(p(cfg))
		if err != nil {
			t.Fatal(err)
		}
		patched, err := configpatcher.Apply(configpatcher.WithConfig(cfg), []configpatcher.Patch{patch})
		if err != nil {
			t.Fatal(err)
		}
		out, err := patched.Config()
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := out.EncodeBytes(encoder.WithComments(encoder.CommentsDisabled))
		if err != nil {
			t.Fatal(err)
		}
		if cfg, err = configloader.NewFromBytes(encoded); err != nil {
			t.Fatal(err)
		}
	}

	return cfg
}

// After minos upgrade-k8s, the configs the library leaves on the nodes must
// equal the render at the new kubernetesVersion, so that plan shows no
// changes and apply has nothing to do.
func TestUpgradeK8sLeavesTheRenderAtTheNewVersion(t *testing.T) {
	for _, talos := range []string{"v1.13.12", "v1.14.8"} {
		t.Run(talos, func(t *testing.T) {
			before := mustRender(t, versionOverrides(talos, "v1.35.5"))
			after := mustRender(t, versionOverrides(talos, "v"+upgradeTarget))

			for i, cfg := range before {
				upgraded := upgradeLikeTheLibrary(t, cfg.Bytes, cfg.Node.Role)
				diff, err := configdiff.DiffConfigs(upgraded, after[i].Config)
				if err != nil {
					t.Fatal(err)
				}
				if diff != "" {
					t.Errorf("%s: upgraded config differs from the %s render:\n%s", cfg.Node.Hostname, upgradeTarget, diff)
				}
			}
		})
	}
}
