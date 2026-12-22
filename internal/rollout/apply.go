package rollout

import (
	"context"
	"errors"
	"fmt"

	"github.com/deepworx/minos/internal/cluster"
)

// Apply is the action that applies each node's rendered config in the mode
// the node's own dry run resolves.
type Apply struct{}

// Decide runs the apply dry run. A node whose config would not change is up
// to date.
func (Apply) Decide(ctx context.Context, port cluster.Port, t Target) (Decision, error) {
	r, err := port.DryRunApply(ctx, t.Node, t.Config)
	if err != nil {
		return Decision{}, err
	}
	if !r.Changed {
		return Decision{UpToDate: true}, nil
	}
	if r.Mode == cluster.ModeUnknown {
		return Decision{}, errors.New("dry run resolved no apply mode")
	}

	return Decision{
		Reboot:  r.Mode == cluster.ModeReboot,
		Mode:    r.Mode,
		Summary: "config changes, apply needs " + r.Mode.Needs(),
	}, nil
}

// Execute applies the config in the decided mode.
func (Apply) Execute(ctx context.Context, port cluster.Port, t Target, d Decision) error {
	if _, err := port.Apply(ctx, t.Node, t.Config, d.Mode); err != nil {
		return fmt.Errorf("apply (%s): %w", d.Mode, err)
	}

	return nil
}
