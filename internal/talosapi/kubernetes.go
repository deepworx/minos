package talosapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/go-kubernetes/kubernetes/ssa"
	"github.com/siderolabs/go-kubernetes/kubernetes/upgrade"
	taloscluster "github.com/siderolabs/talos/pkg/cluster"
	k8supgrade "github.com/siderolabs/talos/pkg/cluster/kubernetes"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"github.com/siderolabs/talos/pkg/machinery/resources/config"
	"google.golang.org/grpc"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

// manifestsReconcileTimeout is talosctl upgrade-k8s' default wait for the
// synced manifests to reconcile.
const manifestsReconcileTimeout = 5 * time.Minute

// KubernetesVersions implements cluster.Reader from the node's active
// machine config, read the way the render reads a rendered one.
func (a *Adapter) KubernetesVersions(ctx context.Context, node state.Node) (cluster.KubernetesVersions, error) {
	mc, err := safe.StateGetByID[*config.MachineConfig](client.WithNode(ctx, node.Address), a.talos.COSI, config.ActiveID)
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("active machine config: %w", err))
	}

	return render.KubernetesVersions(mc.Config()), nil
}

// UpgradeKubernetes implements cluster.Port with the Talos library behind
// talosctl upgrade-k8s, with its defaults: it detects the lowest running
// version, checks for removed APIs, pre-pulls the images, updates the
// control-plane static pods node by node, then the kubelets, and syncs the
// manifests Talos manages with server-side apply and pruning.
//
// It runs on its own Talos client. On a dry run that client turns every
// config apply into a dry run: the library re-applies the unchanged config
// of each control plane even on a dry run.
func (a *Adapter) UpgradeKubernetes(ctx context.Context, u cluster.KubernetesUpgrade) error {
	if len(a.controlPlanes) == 0 {
		return errors.New("no control planes declared")
	}
	tc, err := client.New(ctx, client.WithConfig(a.config), client.WithGRPCDialOptions(grpc.WithChainUnaryInterceptor(applyDryRun(u.DryRun))))
	if err != nil {
		return fmt.Errorf("talos client: %w", err)
	}
	defer tc.Close() //nolint:errcheck

	talos := &taloscluster.ConfigClientProvider{DefaultClient: tc}
	defer talos.Close() //nolint:errcheck
	kube := &taloscluster.KubernetesClient{ClientProvider: talos}
	defer kube.K8sClose() //nolint:errcheck
	provider := &struct {
		taloscluster.ClientProvider
		taloscluster.K8sProvider
	}{talos, kube}

	ctx = client.WithNode(ctx, a.controlPlanes[0].Address)
	from, err := k8supgrade.DetectLowestVersion(ctx, provider, k8supgrade.UpgradeOptions{LogOutput: &upgradeLog{w: u.Log}})
	if err != nil {
		return fmt.Errorf("lowest running Kubernetes version: %w", err)
	}
	opts, err := upgradeOptions(from, u.To, u.DryRun, u.Log)
	if err != nil {
		return err
	}
	opts.Log("upgrading Kubernetes from v%s to v%s", opts.Path.FromVersion(), opts.Path.ToVersion())

	return k8supgrade.Upgrade(ctx, provider, opts)
}

// upgradeOptions are talosctl upgrade-k8s' defaults for an upgrade from
// from to to. A dry run pulls no images. The configs are encoded without
// comments, as the render encodes them. The log lines go to log.
func upgradeOptions(from, to string, dryRun bool, log io.Writer) (k8supgrade.UpgradeOptions, error) {
	path, err := upgrade.NewPath(from, strings.TrimPrefix(to, "v"))
	if err != nil {
		return k8supgrade.UpgradeOptions{}, fmt.Errorf("upgrade path: %w", err)
	}
	if !path.IsSupported() {
		return k8supgrade.UpgradeOptions{}, fmt.Errorf("unsupported upgrade path v%s → v%s", path.FromVersion(), path.ToVersion())
	}

	return k8supgrade.UpgradeOptions{
		Path:                   path,
		DryRun:                 dryRun,
		LogOutput:              &upgradeLog{w: log},
		PrePullImages:          !dryRun,
		UpgradeKubelet:         true,
		EncoderOpt:             encoder.WithComments(encoder.CommentsDisabled),
		KubeletImage:           constants.KubeletImage,
		APIServerImage:         constants.KubernetesAPIServerImage,
		ControllerManagerImage: constants.KubernetesControllerManagerImage,
		SchedulerImage:         constants.KubernetesSchedulerImage,
		ProxyImage:             constants.KubeProxyImage,
		ReconcileTimeout:       manifestsReconcileTimeout,
		InventoryPolicy:        ssa.InventoryPolicyAdoptIfNoInventory,
	}, nil
}

// applyDryRun makes every ApplyConfiguration call a dry run when dryRun is
// set.
func applyDryRun(dryRun bool) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if r, ok := req.(*machineapi.ApplyConfigurationRequest); ok && dryRun && method == machineapi.MachineService_ApplyConfiguration_FullMethodName {
			r.DryRun = true
		}

		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

// upgradeLog indents the library's log lines and ends each with a newline:
// with a LogOutput set, the library writes its lines without one.
type upgradeLog struct{ w io.Writer }

func (l *upgradeLog) Write(p []byte) (int, error) {
	if l.w == nil {
		return len(p), nil
	}
	var b strings.Builder
	for line := range strings.Lines(string(p)) {
		b.WriteString("  " + strings.TrimSuffix(line, "\n") + "\n")
	}
	if _, err := io.WriteString(l.w, b.String()); err != nil {
		return 0, err
	}

	return len(p), nil
}
