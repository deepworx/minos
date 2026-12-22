package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/confdiff"
)

func newDiffCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "diff <old-dir> <new-dir>",
		Short: "Show the per-node differences between two renders",
		Long: "Compare two render directories (<dir>/<cluster>/<hostname>.yaml, e.g. from\n" +
			"minos render --out) as normalized YAML and list the changes per node and path.\n" +
			"A missing directory counts as empty. Differences do not fail the command.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			old, err := confdiff.ReadTree(args[0])
			if err != nil {
				return err
			}
			head, err := confdiff.ReadTree(args[1])
			if err != nil {
				return err
			}
			diffs, err := confdiff.Diff(old, head)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if len(diffs) == 0 {
				fmt.Fprintf(w, "No differences in %d nodes.\n", len(head))

				return nil
			}
			fmt.Fprintf(w, "%d of %d nodes changed (old -> new):\n", len(diffs), max(len(old), len(head)))
			confdiff.WriteDiffs(w, diffs)

			return nil
		},
	}
}
