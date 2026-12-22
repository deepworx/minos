package plan

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/render"
)

// KubernetesChange is a Kubernetes component whose version a rendered
// config would change on its node.
type KubernetesChange struct {
	Component string
	Live      string
	Rendered  string
}

func (c KubernetesChange) String() string {
	live := c.Live
	if live == "" {
		live = "none"
	}

	return fmt.Sprintf("%s %s → %s", c.Component, live, c.Rendered)
}

// componentOrder is the order in which Kubernetes components are reported.
var componentOrder = []string{"kubelet", "kube-apiserver", "kube-controller-manager", "kube-scheduler"}

// KubernetesChanges compares the Kubernetes versions cfg sets with those of
// the node's active config. Only minos upgrade-k8s changes them; apply
// refuses to.
func KubernetesChanges(ctx context.Context, r cluster.Reader, cfg render.NodeConfig) ([]KubernetesChange, error) {
	live, err := r.KubernetesVersions(ctx, cfg.Node)
	if err != nil {
		return nil, fmt.Errorf("kubernetes versions: %w", err)
	}
	var changes []KubernetesChange
	for component, v := range render.KubernetesVersions(cfg.Config) {
		if live[component] != v {
			changes = append(changes, KubernetesChange{Component: component, Live: live[component], Rendered: v})
		}
	}
	slices.SortFunc(changes, func(a, b KubernetesChange) int {
		return slices.Index(componentOrder, a.Component) - slices.Index(componentOrder, b.Component)
	})

	return changes, nil
}

// JoinChanges lists changes for a human.
func JoinChanges(changes []KubernetesChange) string {
	s := make([]string, len(changes))
	for i, c := range changes {
		s[i] = c.String()
	}

	return strings.Join(s, ", ")
}
