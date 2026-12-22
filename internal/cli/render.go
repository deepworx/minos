package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

// DefaultRenderDir is where render writes configs, relative to the repo root.
// It is gitignored.
const DefaultRenderDir = "rendered"

func newRenderCommand() *cobra.Command {
	var root, out, secretsPlaintext string
	var nodes []string
	var yes bool

	cmd := &cobra.Command{
		Use:   "render [cluster...]",
		Short: "Render every node's machine config from the declared state",
		Long: "Render the machine config of every node of the given clusters (default: all\n" +
			"clusters under <root>/cluster with a " + state.IdentityFile + ") into <out>/<cluster>/<hostname>.yaml.\n" +
			"The secrets bundle is decrypted in-process with SOPS and your age key.\n\n" +
			writeConfirmHelp,
		RunE: func(cmd *cobra.Command, args []string) error {
			if out == "" {
				out = filepath.Join(root, DefaultRenderDir)
			}
			if err := confirmWrite(cmd, root, out, "machine configs", yes); err != nil {
				return err
			}

			return runRender(cmd, root, out, args, nodes, secretsPlaintext)
		},
	}
	cmd.Flags().StringVar(&root, "root", ".", "repository root")
	cmd.Flags().StringVar(&out, "out", "", "output directory (default <root>/"+DefaultRenderDir+")")
	addSecretsPlaintextFlag(cmd, &secretsPlaintext)
	cmd.Flags().StringSliceVar(&nodes, "nodes", nil, "comma-separated hostnames to render (default: all)")
	addWriteYesFlag(cmd, &yes)

	return cmd
}

func runRender(cmd *cobra.Command, root, out string, clusters, nodes []string, secretsPlaintext string) error {
	if len(clusters) == 0 {
		var err error
		if clusters, err = discoverClusters(root); err != nil {
			return err
		}
	}

	type job struct {
		name    string
		cluster *state.Cluster
		nodes   []string
	}
	var jobs []job
	matched := map[string]bool{}
	for _, name := range clusters {
		c, err := state.Load(filepath.Join(root, "cluster", name))
		if err != nil {
			return err
		}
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
		jobs = append(jobs, job{name, c, limit})
	}
	for _, n := range nodes {
		if !matched[n] {
			return fmt.Errorf("unknown node %q in clusters %v", n, clusters)
		}
	}

	for _, j := range jobs {
		b, err := loadBundle(j.cluster, secretsPlaintext)
		if err != nil {
			return err
		}
		cfgs, err := render.Render(j.cluster, b, render.Options{Nodes: j.nodes})
		if err != nil {
			return fmt.Errorf("%s: %w", j.name, err)
		}
		dir := filepath.Join(out, j.name)
		if err := render.Write(dir, cfgs); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %d configs in %s\n", j.name, len(cfgs), dir)
	}

	return nil
}

func discoverClusters(root string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(root, "cluster", "*", state.IdentityFile))
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no cluster with %s under %s", state.IdentityFile, filepath.Join(root, "cluster"))
	}
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, filepath.Base(filepath.Dir(m)))
	}
	sort.Strings(names)

	return names, nil
}
