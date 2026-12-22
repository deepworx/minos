// Package cli wires the minos command tree.
package cli

import (
	"github.com/siderolabs/talos/pkg/machinery/gendata"
	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/rollout"
)

// NewRootCommand returns the minos root command reporting the given version.
func NewRootCommand(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "minos",
		Short:         "Generate and roll out Talos machine configs",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.SetVersionTemplate("minos {{.Version}}\ntalos machinery " + gendata.VersionTag + "\n")
	cmd.AddCommand(newRenderCommand())
	cmd.AddCommand(newDiffCommand())
	cmd.AddCommand(newInstallCopiesCommand())
	cmd.AddCommand(newTalosconfigCommand())
	cmd.AddCommand(newPlanCommand(connectTalos))
	cmd.AddCommand(newApplyCommand(connectTalosPort, rollout.DefaultTimeouts()))
	cmd.AddCommand(newUpgradeCommand(connectTalosPort, rollout.DefaultTimeouts()))
	cmd.AddCommand(newUpgradeK8sCommand(connectTalosPort, rollout.DefaultTimeouts()))

	return cmd
}
