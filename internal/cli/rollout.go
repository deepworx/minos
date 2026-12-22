package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
	"github.com/deepworx/minos/internal/talosapi"
)

// connectPortFunc opens the full cluster port. close releases it.
type connectPortFunc func(ctx context.Context, c *state.Cluster, b *secrets.Bundle) (p cluster.Port, close func() error, err error)

func connectTalosPort(ctx context.Context, c *state.Cluster, b *secrets.Bundle) (cluster.Port, func() error, error) {
	a, err := talosapi.Connect(ctx, c, b)
	if err != nil {
		return nil, nil, err
	}

	return a, a.Close, nil
}

// rolloutCommand describes a command that rolls an action out node by node:
// apply or upgrade.
type rolloutCommand struct {
	use, short, long string
	// prompt is the verb of the per-node question, e.g. "apply to".
	prompt string
	// action builds the per-node action for the loaded cluster.
	action func(c *state.Cluster) (rollout.Action, error)
	// forceDrainFlag offers --force-drain, for an action that does not
	// always drain.
	forceDrainFlag bool
	// check, if set, may refuse the rollout before any node is touched.
	check func(ctx context.Context, r cluster.Reader, c *state.Cluster, cfgs []render.NodeConfig, timeouts rollout.Timeouts) error
}

// rolloutFlags are the flags of a rollout command.
type rolloutFlags struct {
	root       string
	nodes      []string
	yes        bool
	forceDrain bool
}

func newRolloutCommand(rc rolloutCommand, connect connectPortFunc, timeouts rollout.Timeouts) *cobra.Command {
	var f rolloutFlags

	cmd := &cobra.Command{
		Use:   rc.use + " <cluster>",
		Short: rc.short,
		Long:  rc.long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRollout(cmd, rc, connect, timeouts, args[0], f)
		},
	}
	cmd.Flags().StringVar(&f.root, "root", ".", "repository root")
	cmd.Flags().StringSliceVar(&f.nodes, "nodes", nil, "comma-separated hostnames to roll out to (default: all)")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "do not ask before each node")
	if rc.forceDrainFlag {
		cmd.Flags().BoolVar(&f.forceDrain, "force-drain", false, "drain every node that changes, also when the change does not reboot it")
	}

	return cmd
}

func runRollout(cmd *cobra.Command, rc rolloutCommand, connect connectPortFunc, timeouts rollout.Timeouts, name string, f rolloutFlags) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	c, err := state.Load(filepath.Join(f.root, "cluster", name))
	if err != nil {
		return err
	}
	b, err := bundle.Load(c.SecretsPath())
	if err != nil {
		return err
	}
	cfgs, err := render.Render(c, b, render.Options{Nodes: f.nodes})
	if err != nil {
		return err
	}
	action, err := rc.action(c)
	if err != nil {
		return err
	}
	targets := make([]rollout.Target, 0, len(cfgs))
	for _, cfg := range cfgs {
		targets = append(targets, rollout.Target{Node: cfg.Node, Config: cfg.Bytes})
	}
	port, closeFn, err := connect(ctx, c, b)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer closeFn() //nolint:errcheck
	if rc.check != nil {
		if err := rc.check(ctx, port, c, cfgs, timeouts); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	opts := rollout.Options{ControlPlanes: c.ControlPlanes(), Timeouts: timeouts, ForceDrain: f.forceDrain, Out: out}
	if !f.yes {
		opts.Confirm = promptConfirm(cmd.InOrStdin(), out, rc.prompt)
	}
	report, err := rollout.Run(ctx, port, action, targets, opts)
	fmt.Fprintln(out, "\nnode states:")
	report.Print(out)
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: interrupted", name)
	case err != nil:
		return fmt.Errorf("%s: %w", name, err)
	}

	return nil
}

// perNodeHelp lists a rollout command's steps per node. decide, drain and
// change are the command's own steps; gate qualifies the gate.
func perNodeHelp(decide, drain, change, gate string) string {
	steps := []string{
		decide + " A node that is up to date is not changed, only verified (see Resume below).",
		"Ask for confirmation (skip with --yes).",
		drain,
		change,
		"The gate" + gate + ": " + rollout.GateSteps + ".",
	}
	var b strings.Builder
	b.WriteString("Per node:\n\n")
	for i, step := range steps {
		prefix := fmt.Sprintf("  %d. ", i+1)
		b.WriteString(wrap(step, prefix, strings.Repeat(" ", len(prefix))))
	}
	b.WriteString("\n")

	return b.String()
}

// wrap fills text into lines of at most 78 characters, the first starting
// with first and the others with rest.
func wrap(text, first, rest string) string {
	const width = 78
	var b strings.Builder
	line := first
	empty := true
	for _, word := range strings.Fields(text) {
		if !empty && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			b.WriteString(line + "\n")
			line, empty = rest, true
		}
		if !empty {
			line += " "
		}
		line += word
		empty = false
	}
	b.WriteString(line + "\n")

	return b.String()
}

// resumeHelp explains how a rerun of the command resumes it.
func resumeHelp(use string) string {
	return "Resume: rerun the same " + use + " command. Nodes that are up to date are not\n" +
		"changed again, but each is verified before the rollout moves past it: a\n" +
		"cordoned up-to-date node stops the rollout, and the node must pass the\n" +
		"gate without the boot ID step. So the rerun continues at the first node\n" +
		"not done and never moves past a node that was changed but did not come\n" +
		"back. minos never uncordons a node it did not cordon in this run: if the\n" +
		"stopped run left a node cordoned, check it and uncordon it yourself before\n" +
		"the rerun, or it stays cordoned.\n\n"
}

// stepLine records the timeout of one read or change call.
func stepLine(t rollout.Timeouts) string {
	return fmt.Sprintf("  one read or change call         %s\n", t.Step)
}

// waitsHelp records a rollout's timeouts, Ctrl-C and credentials.
// changeLines are the command's own change-call timeouts.
func waitsHelp(t rollout.Timeouts, changeLines string) string {
	return "Every wait has a timeout. A timeout stops the rollout, leaves the node as it\n" +
		"is and never moves on to the next node. Timeouts:\n\n" +
		fmt.Sprintf("  drain (evicted pods gone)       %s\n", t.Drain) +
		fmt.Sprintf("  reboot (boot ID change)         %s\n", t.Reboot) +
		fmt.Sprintf("  node Ready                      %s\n", t.NodeReady) +
		fmt.Sprintf("  etcd healthy and apiserver up   %s\n", t.ControlPlane) +
		fmt.Sprintf("  no newly unready pods           %s\n", t.Pods) +
		changeLines +
		fmt.Sprintf("  poll interval                   %s\n\n", t.Poll) +
		"Ctrl-C lets a running change call finish, stops before the next step and\n" +
		"prints the state each node is left in. A second Ctrl-C exits at once.\n\n" +
		"Talos and Kubernetes credentials are derived in memory from the secrets bundle."
}

// promptConfirm asks on out, e.g. "apply to <node>? [y/N]", and reads the
// answer from in. Only "y" or "yes" goes ahead.
func promptConfirm(in io.Reader, out io.Writer, verb string) rollout.ConfirmFunc {
	lines := bufio.NewReader(in)

	return func(ctx context.Context, node state.Node, _ rollout.Decision) (bool, error) {
		fmt.Fprintf(out, "  %s %s? [y/N] ", verb, node.Hostname)
		type answer struct {
			line string
			err  error
		}
		got := make(chan answer, 1)
		go func() {
			line, err := lines.ReadString('\n')
			got <- answer{line, err}
		}()
		select {
		case <-ctx.Done():
			fmt.Fprintln(out)

			return false, ctx.Err()
		case a := <-got:
			if a.err != nil && !errors.Is(a.err, io.EOF) {
				return false, a.err
			}
			if a.err != nil && a.line == "" {
				fmt.Fprintln(out)
			}
			switch strings.ToLower(strings.TrimSpace(a.line)) {
			case "y", "yes":
				return true, nil
			default:
				return false, nil
			}
		}
	}
}
