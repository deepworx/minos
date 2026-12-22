package talosapi

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/siderolabs/talos/pkg/machinery/api/common"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"

	"github.com/deepworx/minos/internal/state"
)

// systemContainerd is where talosctl pulls installer images: the CRI
// containerd's system namespace.
var systemContainerd = &common.ContainerdInstance{
	Driver:    common.ContainerDriver_CRI,
	Namespace: common.ContainerdNamespace_NS_SYSTEM,
}

// InstallUpgrade implements cluster.Port the way talosctl 1.13 upgrades:
// ImageService.Pull, then LifecycleService.Upgrade, which installs to disk
// without draining or rebooting. The deprecated MachineService.Upgrade is
// not used, because it runs Talos' own drain, which ignores our PDB rules.
func (a *Adapter) InstallUpgrade(ctx context.Context, node state.Node, image string) error {
	nctx := client.WithNode(ctx, node.Address)
	pull, err := a.talos.ImageClient.Pull(nctx, &machineapi.ImageServicePullRequest{Containerd: systemContainerd, ImageRef: image})
	if err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	for {
		_, err := pull.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("pull %s: %w", image, err)
		}
	}

	up, err := a.talos.LifecycleClient.Upgrade(nctx, &machineapi.LifecycleServiceUpgradeRequest{
		Containerd: systemContainerd,
		Source:     &machineapi.InstallArtifactsSource{ImageName: image},
	})
	if err != nil {
		return fmt.Errorf("install %s: %w", image, err)
	}
	exited := false
	for {
		resp, err := up.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("install %s: %w", image, err)
		}
		if p, ok := resp.GetProgress().GetResponse().(*machineapi.LifecycleServiceInstallProgress_ExitCode); ok {
			if p.ExitCode != 0 {
				return fmt.Errorf("install %s: exit code %d", image, p.ExitCode)
			}
			exited = true
		}
	}
	if !exited {
		return fmt.Errorf("install %s: stream ended without an exit code", image)
	}

	return nil
}

// Reboot implements cluster.Port with a default-mode reboot.
func (a *Adapter) Reboot(ctx context.Context, node state.Node) error {
	if err := a.talos.Reboot(client.WithNode(ctx, node.Address)); err != nil {
		return fmt.Errorf("reboot: %w", err)
	}

	return nil
}
