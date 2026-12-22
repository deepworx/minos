package rollout

import (
	"context"
	"fmt"
	"time"

	"github.com/deepworx/minos/internal/cluster"
)

// Upgrade is the action that installs Image on each node and reboots it
// into it. Image must be the installer image the render computes, and
// Target the installer it identifies.
type Upgrade struct {
	Image  string
	Target cluster.Installer
}

// Decide reads the node's running installer. A node that already runs the
// target, schematic ID included, is up to date.
func (u Upgrade) Decide(ctx context.Context, port cluster.Port, t Target) (Decision, error) {
	running, err := port.RunningInstaller(ctx, t.Node)
	if err != nil {
		return Decision{}, err
	}
	if running.Matches(u.Target) {
		return Decision{UpToDate: true}, nil
	}

	return Decision{
		Reboot: true,
		Summary: fmt.Sprintf("upgrade %s schematic %s → %s schematic %s",
			running.Version, running.SchematicID, u.Target.Version, u.Target.SchematicID),
	}, nil
}

// Execute installs the image, then reboots the node into it.
func (u Upgrade) Execute(ctx context.Context, port cluster.Port, t Target, _ Decision) error {
	if err := port.InstallUpgrade(ctx, t.Node, u.Image); err != nil {
		return fmt.Errorf("install %s: %w", u.Image, err)
	}
	if err := port.Reboot(ctx, t.Node); err != nil {
		return fmt.Errorf("reboot after the install: %w", err)
	}

	return nil
}

// ExecuteTimeout gives the image pull and install Timeouts.Install instead
// of the step timeout.
func (Upgrade) ExecuteTimeout(t Timeouts) time.Duration {
	return t.Install
}
