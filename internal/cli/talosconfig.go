package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/state"
	"github.com/deepworx/minos/internal/talosapi"
)

// TalosconfigTTL is the lifetime of the admin cert in a written talosconfig:
// long enough for a working day of talosctl, short enough that a forgotten
// file is useless by the next day.
const TalosconfigTTL = 8 * time.Hour

func newTalosconfigCommand() *cobra.Command {
	var root, out string
	var yes bool

	cmd := &cobra.Command{
		Use:   "talosconfig <cluster>",
		Short: "Write a talosconfig with a short-lived admin cert for talosctl",
		Long: "Write a talosconfig for hand use with talosctl: the control planes as endpoints,\n" +
			"every node as nodes, and a fresh os:admin client cert signed by the cluster's\n" +
			"OS CA that expires after " + fmt.Sprintf("%gh", TalosconfigTTL.Hours()) + ". Run it again for a new cert.\n" +
			"The file is written owner-only (default <root>/" + DefaultRenderDir + "/<cluster>/talosconfig, gitignored).\n" +
			writeConfirmHelp + "\n\n" +
			"minos itself never reads or writes a talosconfig: plan and rollout derive\n" +
			"their credentials in memory from the secrets bundle.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if out == "" {
				out = filepath.Join(root, DefaultRenderDir, name, "talosconfig")
			}
			if err := confirmWrite(cmd, root, out, "a talosconfig with an admin cert", yes); err != nil {
				return err
			}
			c, err := state.Load(filepath.Join(root, "cluster", name))
			if err != nil {
				return err
			}
			b, err := bundle.Load(c.SecretsPath())
			if err != nil {
				return err
			}
			cfg, err := talosapi.ClientConfig(c, b, TalosconfigTTL)
			if err != nil {
				return err
			}
			raw, err := cfg.Bytes()
			if err != nil {
				return err
			}
			if err := writeOwnerOnly(out, raw); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: talosconfig in %s, admin cert valid for %s\n", name, out, TalosconfigTTL)

			return nil
		},
	}
	cmd.Flags().StringVar(&root, "root", ".", "repository root")
	cmd.Flags().StringVar(&out, "out", "", "output file (default <root>/"+DefaultRenderDir+"/<cluster>/talosconfig)")
	addWriteYesFlag(cmd, &yes)

	return cmd
}

func writeOwnerOnly(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}

	return os.Chmod(path, 0o600)
}
