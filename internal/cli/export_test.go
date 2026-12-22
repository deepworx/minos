package cli

import (
	"context"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// NewPlanCommand returns the plan command connected to r instead of a live
// cluster.
func NewPlanCommand(r cluster.Reader) *cobra.Command {
	return newPlanCommand(func(context.Context, *state.Cluster, *secrets.Bundle) (cluster.Reader, func() error, error) {
		return r, func() error { return nil }, nil
	})
}
