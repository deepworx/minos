package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/plan"
	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
)

func newApplyCommand(connect connectPortFunc, timeouts rollout.Timeouts) *cobra.Command {
	return newRolloutCommand(rolloutCommand{
		use:            "apply",
		short:          "Apply the rendered configs node by node, control planes first",
		long:           applyHelp(timeouts),
		prompt:         "apply to",
		action:         func(*state.Cluster) (rollout.Action, error) { return rollout.Apply{}, nil },
		forceDrainFlag: true,
		check:          refuseKubernetesChanges,
	}, connect, timeouts)
}

// refuseKubernetesChanges refuses an apply whose configs would change the
// Kubernetes version of a node: one node at a time, a kubelet could end up
// newer than the apiservers. minos upgrade-k8s changes it in the order
// Kubernetes needs.
func refuseKubernetesChanges(ctx context.Context, r cluster.Reader, c *state.Cluster, cfgs []render.NodeConfig, t rollout.Timeouts) error {
	for _, cfg := range cfgs {
		rctx, cancel := context.WithTimeout(ctx, t.Step)
		changes, err := plan.KubernetesChanges(rctx, r, cfg)
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %w", cfg.Node.Hostname, err)
		}
		if len(changes) > 0 {
			return fmt.Errorf("%s: the config changes Kubernetes (%s); apply never changes the Kubernetes version, run minos upgrade-k8s %s first",
				cfg.Node.Hostname, plan.JoinChanges(changes), filepath.Base(c.Dir))
		}
	}

	return nil
}

func applyHelp(t rollout.Timeouts) string {
	return "Render every node's config and roll it out strictly one node at a time,\n" +
		"control planes first, then workers. " +
		perNodeHelp(
			"Dry run: would the config change the node?",
			"Reboot-mode applies only, or every changed node with --force-drain: drain the node (see below).",
			"Apply in the mode the dry run resolved. A staged apply takes effect at the node's next "+
				"reboot; it is reported as staged, not done.",
			", also after live (no-reboot) applies",
		) +
		"apply refuses, before it touches a node, configs that would change the\n" +
		"Kubernetes version of a node (the kubelet or control-plane image tags against\n" +
		"the node's active config): run minos upgrade-k8s for that.\n\n" +
		resumeHelp("apply") +
		drainHelp(t) +
		waitsHelp(t, stepLine(t))
}
