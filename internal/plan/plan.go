// Package plan shows, per node, what an apply and an upgrade would do,
// without changing the cluster.
package plan

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

// Options tune a plan.
type Options struct {
	// Nodes limits the plan to these hostnames. Empty plans every node.
	Nodes []string
}

// NodePlan is the plan of one node.
type NodePlan struct {
	Node    state.Node
	Apply   cluster.ApplyResult
	Running cluster.Installer
	Target  cluster.Installer
	// Kubernetes are the Kubernetes components whose version the config
	// would change.
	Kubernetes []KubernetesChange
	// Err is set when the node could not be planned.
	Err error
}

// UpgradeNeeded reports whether the node runs another installer than the
// target, by version or by schematic.
func (p NodePlan) UpgradeNeeded() bool {
	return !p.Running.Matches(p.Target)
}

// Make renders the cluster's configs and asks each node, in declaration
// order, what applying its config would do and which installer it runs. A
// node that cannot be asked gets an Err; the other nodes are still planned.
func Make(ctx context.Context, r cluster.Reader, c *state.Cluster, b *secrets.Bundle, opts Options) ([]NodePlan, error) {
	cfgs, err := render.Render(c, b, render.Options{Nodes: opts.Nodes})
	if err != nil {
		return nil, err
	}
	target, err := render.TargetInstaller(c)
	if err != nil {
		return nil, err
	}
	plans := make([]NodePlan, 0, len(cfgs))
	for _, cfg := range cfgs {
		p := NodePlan{Node: cfg.Node, Target: target}
		p.Apply, p.Err = r.DryRunApply(ctx, cfg.Node, cfg.Bytes)
		if p.Err == nil {
			p.Running, p.Err = r.RunningInstaller(ctx, cfg.Node)
		}
		if p.Err == nil {
			p.Kubernetes, p.Err = KubernetesChanges(ctx, r, cfg)
		}
		plans = append(plans, p)
	}

	return plans, nil
}

// Print writes the plans for a human.
func Print(w io.Writer, plans []NodePlan) {
	for i, p := range plans {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s (%s)\n", p.Node.Hostname, p.Node.Address)
		if p.Err != nil {
			fmt.Fprintf(w, "  error: %v\n", p.Err)

			continue
		}
		printUpgrade(w, p)
		if len(p.Kubernetes) > 0 {
			fmt.Fprintf(w, "  kubernetes: changes %s; apply refuses it, run minos upgrade-k8s\n", JoinChanges(p.Kubernetes))
		}
		if !p.Apply.Changed {
			fmt.Fprintln(w, "  config: no changes")

			continue
		}
		fmt.Fprintf(w, "  config: changes, apply needs %s\n", p.Apply.Mode.Needs())
		for line := range strings.Lines(p.Apply.Diff) {
			fmt.Fprintf(w, "    %s", line)
		}
		if !strings.HasSuffix(p.Apply.Diff, "\n") {
			fmt.Fprintln(w)
		}
	}
}

func printUpgrade(w io.Writer, p NodePlan) {
	switch {
	case !p.UpgradeNeeded():
		fmt.Fprintf(w, "  upgrade: not needed (%s, schematic %s)\n", p.Running.Version, p.Running.SchematicID)
	case p.Running.SchematicID == p.Target.SchematicID:
		fmt.Fprintf(w, "  upgrade: needed, %s → %s\n", p.Running.Version, p.Target.Version)
	case p.Running.Matches(cluster.Installer{Version: p.Target.Version, SchematicID: p.Running.SchematicID}):
		fmt.Fprintf(w, "  upgrade: needed, schematic %s → %s\n", p.Running.SchematicID, p.Target.SchematicID)
	default:
		fmt.Fprintf(w, "  upgrade: needed, %s schematic %s → %s schematic %s\n",
			p.Running.Version, p.Running.SchematicID, p.Target.Version, p.Target.SchematicID)
	}
}
