package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/rollout"
	"github.com/deepworx/minos/internal/state"
)

type upgradeK8sFlags struct {
	root   string
	yes    bool
	dryRun bool
}

func newUpgradeK8sCommand(connect connectPortFunc, timeouts rollout.Timeouts) *cobra.Command {
	var f upgradeK8sFlags

	cmd := &cobra.Command{
		Use:   "upgrade-k8s <cluster>",
		Short: "Upgrade Kubernetes to the declared kubernetesVersion, then run the gate on every node",
		Long:  upgradeK8sHelp(timeouts),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runUpgradeK8s(cmd, connect, timeouts, args[0], f)
		},
	}
	cmd.Flags().StringVar(&f.root, "root", ".", "repository root")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "do not ask before the upgrade")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "show the planned component and manifest changes and change nothing")

	return cmd
}

func runUpgradeK8s(cmd *cobra.Command, connect connectPortFunc, timeouts rollout.Timeouts, name string, f upgradeK8sFlags) error {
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
	target := c.Data.KubernetesVersion
	upgrade := cluster.KubernetesUpgrade{To: target, DryRun: f.dryRun, Log: out}
	if !f.yes && !f.dryRun {
		confirm := promptConfirm(cmd.InOrStdin(), out, "upgrade Kubernetes to "+target+" on")
		ok, err := confirm(ctx, state.Node{Hostname: name}, rollout.Decision{})
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%s: %w", name, rollout.ErrDeclined)
		}
	}
	port, closeFn, err := connect(ctx, c, b)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer closeFn() //nolint:errcheck

	if f.dryRun {
		if err := port.UpgradeKubernetes(ctx, upgrade); err != nil {
			return fmt.Errorf("%s: dry run: %w", name, err)
		}
		fmt.Fprintln(out, "\ndry run: nothing changed")

		return nil
	}

	change := func(ctx context.Context, p cluster.Port) error { return p.UpgradeKubernetes(ctx, upgrade) }
	opts := rollout.Options{ControlPlanes: c.ControlPlanes(), Timeouts: timeouts, Out: out}
	report, err := rollout.RunCluster(ctx, port, c.Nodes, change, opts)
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

func upgradeK8sHelp(t rollout.Timeouts) string {
	return "Upgrade Kubernetes on the whole cluster to the kubernetesVersion in data.yaml,\n" +
		"from the lowest version the cluster runs now. Raise kubernetesVersion in the\n" +
		"state first: the target comes only from there. apply refuses a config that\n" +
		"changes the Kubernetes version, so an upgrade always goes through this command.\n\n" +
		"The upgrade runs the Talos library behind talosctl upgrade-k8s, with its\n" +
		"defaults: checks for removed APIs, pre-pulls the images, updates\n" +
		"kube-apiserver, kube-controller-manager and kube-scheduler control plane by\n" +
		"control plane, then the kubelet of every node, then syncs the manifests Talos\n" +
		"manages (server-side apply, with pruning). Running it on the version the\n" +
		"cluster already runs only syncs the manifests.\n\n" +
		wrap("Before the upgrade minos records which pods are not Ready; after it, the gate "+
			"runs on every node, control planes first: "+rollout.GateSteps+".", "", "") + "\n" +
		"--dry-run shows the planned component and manifest changes and changes\n" +
		"nothing: it pulls no images and turns every config apply into a dry run.\n" +
		"Without --yes, minos asks once before the upgrade.\n\n" +
		"Timeouts:\n\n" +
		fmt.Sprintf("  Kubernetes upgrade              %s\n", t.ClusterChange) +
		fmt.Sprintf("  node Ready                      %s\n", t.NodeReady) +
		fmt.Sprintf("  etcd healthy and apiserver up   %s\n", t.ControlPlane) +
		fmt.Sprintf("  no newly unready pods           %s\n", t.Pods) +
		stepLine(t) +
		fmt.Sprintf("  poll interval                   %s\n\n", t.Poll) +
		"Ctrl-C lets the running upgrade finish, stops before the gate and prints the\n" +
		"state each node is left in. A second Ctrl-C exits at once.\n\n" +
		"Talos and Kubernetes credentials are derived in memory from the secrets bundle."
}
