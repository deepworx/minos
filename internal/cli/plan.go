package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/plan"
	"github.com/deepworx/minos/internal/state"
	"github.com/deepworx/minos/internal/talosapi"
)

// connectFunc opens the read side of the cluster port. close releases it.
type connectFunc func(ctx context.Context, c *state.Cluster, b *secrets.Bundle) (r cluster.Reader, close func() error, err error)

func connectTalos(ctx context.Context, c *state.Cluster, b *secrets.Bundle) (cluster.Reader, func() error, error) {
	a, err := talosapi.Connect(ctx, c, b)
	if err != nil {
		return nil, nil, err
	}

	return a, a.Close, nil
}

func newPlanCommand(connect connectFunc) *cobra.Command {
	var root string
	var nodes []string

	cmd := &cobra.Command{
		Use:   "plan <cluster>",
		Short: "Show per node what an apply and an upgrade would do (read-only)",
		Long: "Render every node's config and run the apply dry run against the live node.\n" +
			"For each node, show the config diff, the apply mode it needs (no reboot,\n" +
			"reboot, staged) and whether an upgrade is needed, by comparing the running\n" +
			"Talos version and schematic ID with the declared ones. When the config\n" +
			"would change the node's Kubernetes version, plan says so: apply refuses\n" +
			"that change, minos upgrade-k8s makes it.\n\n" +
			"plan is read-only: it changes nothing on the cluster and writes no file.\n" +
			"Talos and Kubernetes credentials are derived in memory from the secrets bundle.\n" +
			"The diff comes from the node and can show secrets in clear text if they change.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runPlan(cmd, connect, root, args[0], nodes)
		},
	}
	cmd.Flags().StringVar(&root, "root", ".", "repository root")
	cmd.Flags().StringSliceVar(&nodes, "nodes", nil, "comma-separated hostnames to plan (default: all)")

	return cmd
}

func runPlan(cmd *cobra.Command, connect connectFunc, root, name string, nodes []string) error {
	c, err := state.Load(filepath.Join(root, "cluster", name))
	if err != nil {
		return err
	}
	b, err := bundle.Load(c.SecretsPath())
	if err != nil {
		return err
	}
	r, closeFn, err := connect(cmd.Context(), c, b)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer closeFn() //nolint:errcheck

	plans, err := plan.Make(cmd.Context(), r, c, b, plan.Options{Nodes: nodes})
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	plan.Print(cmd.OutOrStdout(), plans)

	failed := 0
	for _, p := range plans {
		if p.Err != nil {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%s: %d of %d nodes could not be planned", name, failed, len(plans))
	}

	return nil
}
