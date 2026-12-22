package cli

import (
	"context"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
)

// NewApplyCommand returns the apply command connected to p instead of a
// live cluster, waiting with the given timeouts.
func NewApplyCommand(p cluster.Port, timeouts rollout.Timeouts) *cobra.Command {
	return newApplyCommand(func(context.Context, *state.Cluster, *secrets.Bundle) (cluster.Port, func() error, error) {
		return p, func() error { return nil }, nil
	}, timeouts)
}

// NewUpgradeCommand returns the upgrade command connected to p instead of a
// live cluster, waiting with the given timeouts.
func NewUpgradeCommand(p cluster.Port, timeouts rollout.Timeouts) *cobra.Command {
	return newUpgradeCommand(func(context.Context, *state.Cluster, *secrets.Bundle) (cluster.Port, func() error, error) {
		return p, func() error { return nil }, nil
	}, timeouts)
}

// NewUpgradeK8sCommand returns the upgrade-k8s command connected to p
// instead of a live cluster, waiting with the given timeouts.
func NewUpgradeK8sCommand(p cluster.Port, timeouts rollout.Timeouts) *cobra.Command {
	return newUpgradeK8sCommand(func(context.Context, *state.Cluster, *secrets.Bundle) (cluster.Port, func() error, error) {
		return p, func() error { return nil }, nil
	}, timeouts)
}
