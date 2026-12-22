package cli

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

func newInstallCopiesCommand() *cobra.Command {
	var root, dir string
	var nodes []string
	var yes bool

	cmd := &cobra.Command{
		Use:   "install-copies [cluster...]",
		Short: "Write install copies named by machine UUID",
		Long: "Render the machine config of every node of the given clusters (default: all\n" +
			"clusters under <root>/cluster with a " + state.IdentityFile + ") and write it to\n" +
			"<dir>/<machine-UUID>.yaml, owner-only. " + writeConfirmHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInstallCopies(cmd, root, dir, args, nodes, yes)
		},
	}
	cmd.Flags().StringVar(&root, "root", ".", "repository root")
	cmd.Flags().StringVar(&dir, "dir", "", "directory to write the install copies to (required)")
	cmd.Flags().StringSliceVar(&nodes, "nodes", nil, "comma-separated hostnames to write (default: all)")
	addWriteYesFlag(cmd, &yes)
	_ = cmd.MarkFlagRequired("dir")

	return cmd
}

func runInstallCopies(cmd *cobra.Command, root, dir string, clusters, nodes []string, yes bool) error {
	if len(clusters) == 0 {
		var err error
		if clusters, err = discoverClusters(root); err != nil {
			return err
		}
	}

	loaded := make([]*state.Cluster, 0, len(clusters))
	for _, name := range clusters {
		c, err := state.Load(filepath.Join(root, "cluster", name))
		if err != nil {
			return err
		}
		loaded = append(loaded, c)
	}
	if err := checkUniqueMachineUUIDs(loaded); err != nil {
		return err
	}

	var cfgs []render.NodeConfig
	matched := map[string]bool{}
	for i, c := range loaded {
		var limit []string
		for _, n := range c.Nodes {
			if slices.Contains(nodes, n.Hostname) {
				limit = append(limit, n.Hostname)
				matched[n.Hostname] = true
			}
		}
		if len(nodes) > 0 && len(limit) == 0 {
			continue
		}
		b, err := bundle.Load(c.SecretsPath())
		if err != nil {
			return err
		}
		rendered, err := render.Render(c, b, render.Options{Nodes: limit})
		if err != nil {
			return fmt.Errorf("%s: %w", clusters[i], err)
		}
		cfgs = append(cfgs, rendered...)
	}
	for _, n := range nodes {
		if !matched[n] {
			return fmt.Errorf("unknown node %q in clusters %v", n, clusters)
		}
	}

	if err := confirmWrite(cmd, root, dir, fmt.Sprintf("%d install copies", len(cfgs)), yes); err != nil {
		return err
	}

	if err := render.WriteInstallCopies(dir, cfgs); err != nil {
		return err
	}
	for _, c := range cfgs {
		fmt.Fprintf(cmd.OutOrStdout(), "%s -> %s\n", c.Node.Hostname, filepath.Join(dir, c.Node.MachineUUID+".yaml"))
	}

	return nil
}

// checkUniqueMachineUUIDs refuses a machine UUID shared across clusters, whose
// install copies would overwrite each other. state.Load checks within one.
func checkUniqueMachineUUIDs(clusters []*state.Cluster) error {
	owner := map[string]string{}
	for _, c := range clusters {
		for _, n := range c.Nodes {
			if other, ok := owner[n.MachineUUID]; ok {
				return fmt.Errorf("machineUUID %s declared by %s and %s", n.MachineUUID, other, n.Hostname)
			}
			owner[n.MachineUUID] = n.Hostname
		}
	}

	return nil
}
