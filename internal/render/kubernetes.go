package render

import (
	"strings"

	coreconfig "github.com/siderolabs/talos/pkg/machinery/config"

	"github.com/deepworx/minos/internal/cluster"
)

// KubernetesVersions reads the Kubernetes versions a machine config sets
// from its image tags, under any config contract. It works on a rendered
// config and on a node's live one alike.
func KubernetesVersions(cfg coreconfig.Config) cluster.KubernetesVersions {
	v := cluster.KubernetesVersions{}
	if k := cfg.K8sKubeletConfig(); k != nil {
		v["kubelet"] = imageTag(k.Image())
	}
	if cfg.Machine() == nil || !cfg.Machine().Type().IsControlPlane() {
		return v
	}
	if c := cfg.K8sAPIServerConfig(); c != nil {
		v["kube-apiserver"] = imageTag(c.Image())
	}
	if c := cfg.K8sControllerManagerConfig(); c != nil {
		v["kube-controller-manager"] = imageTag(c.Image())
	}
	if c := cfg.K8sSchedulerConfig(); c != nil {
		v["kube-scheduler"] = imageTag(c.Image())
	}

	return v
}

// imageTag is the tag of an image reference, without a digest, or "" if it
// has none.
func imageTag(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	name := ref[strings.LastIndex(ref, "/")+1:]
	_, tag, _ := strings.Cut(name, ":")

	return tag
}
