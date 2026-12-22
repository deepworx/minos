package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
)

func newUpgradeCommand(connect connectPortFunc, timeouts rollout.Timeouts) *cobra.Command {
	return newRolloutCommand(rolloutCommand{
		use:    "upgrade",
		short:  "Upgrade Talos node by node to the rendered installer image, control planes first",
		long:   upgradeHelp(timeouts),
		prompt: "upgrade",
		action: upgradeAction,
	}, connect, timeouts)
}

// upgradeAction upgrades to exactly the installer image the render puts
// into every node's config.
func upgradeAction(c *state.Cluster) (rollout.Action, error) {
	target, image, err := render.Installer(c)
	if err != nil {
		return nil, err
	}

	return rollout.Upgrade{Image: image, Target: target}, nil
}

func upgradeHelp(t rollout.Timeouts) string {
	return "Upgrade Talos strictly one node at a time, control planes first, then\n" +
		"workers, to the installer image the render computes: the declared Talos\n" +
		"version and Image Factory schematic. " +
		perNodeHelp(
			"Read the running Talos version and schematic ID: does the node already run the target?",
			"Drain the node (see below). Every upgrade drains.",
			"Pull and install the image, then reboot the node into it. Talos' own drain is never used.",
			"",
		) +
		"An upgrade does not apply configs. Apply first when the config changes too,\n" +
		"unless the running Talos cannot read the new config (1.13 to 1.14): then\n" +
		"upgrade first.\n\n" +
		resumeHelp("upgrade") +
		drainHelp(t) +
		waitsHelp(t, stepLine(t)+fmt.Sprintf("  install and reboot call         %s\n", t.Install))
}
