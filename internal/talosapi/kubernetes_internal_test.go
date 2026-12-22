package talosapi

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/siderolabs/go-kubernetes/kubernetes/ssa"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/constants"
	"google.golang.org/grpc"
)

func TestUpgradeOptionsKeepUpstreamDefaults(t *testing.T) {
	o, err := upgradeOptions("1.35.5", "v1.36.8", false, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}

	if !o.PrePullImages || !o.UpgradeKubelet || o.DryRun {
		t.Errorf("pre-pull %v, upgrade kubelet %v, dry run %v; want true, true, false", o.PrePullImages, o.UpgradeKubelet, o.DryRun)
	}
	if o.NoPrune || o.ForceManifests || o.SkipManifestWait || o.InventoryPolicy != ssa.InventoryPolicyAdoptIfNoInventory || o.ReconcileTimeout != 5*time.Minute {
		t.Errorf("manifest sync %+v, want talosctl's defaults", o)
	}
	images := map[string]string{
		o.KubeletImage: constants.KubeletImage, o.APIServerImage: constants.KubernetesAPIServerImage,
		o.ControllerManagerImage: constants.KubernetesControllerManagerImage,
		o.SchedulerImage:         constants.KubernetesSchedulerImage, o.ProxyImage: constants.KubeProxyImage,
	}
	for got, want := range images {
		if got != want {
			t.Errorf("image %q, want %q", got, want)
		}
	}
	if from, to := o.Path.FromVersion(), o.Path.ToVersion(); from != "1.35.5" || to != "1.36.8" {
		t.Errorf("path %s → %s, want 1.35.5 → 1.36.8", from, to)
	}
	if err := o.Validate(); err != nil {
		t.Error(err)
	}
}

func TestDryRunUpgradeOptionsPullNoImages(t *testing.T) {
	o, err := upgradeOptions("1.35.5", "v1.36.8", true, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}

	if !o.DryRun || o.PrePullImages {
		t.Errorf("dry run %v, pre-pull %v; want true, false", o.DryRun, o.PrePullImages)
	}
}

func TestUpgradeOptionsAcceptTheRunningVersion(t *testing.T) {
	if _, err := upgradeOptions("1.35.5", "v1.35.5", false, &bytes.Buffer{}); err != nil {
		t.Errorf("want the manifest sync on the running version, got %v", err)
	}
}

func TestUpgradeOptionsRefuseAnUnsupportedPath(t *testing.T) {
	if _, err := upgradeOptions("1.35.5", "v1.37.1", false, &bytes.Buffer{}); err == nil {
		t.Error("want an error for an upgrade that skips a minor version")
	}
}

func TestUpgradeLogEndsEveryLine(t *testing.T) {
	var out bytes.Buffer
	o, err := upgradeOptions("1.35.5", "v1.36.8", false, &out)
	if err != nil {
		t.Fatal(err)
	}

	o.Log("updating %q", "kube-apiserver")
	o.Log("done\n")

	if got, want := out.String(), "  updating \"kube-apiserver\"\n  done\n"; got != want {
		t.Errorf("log %q, want %q", got, want)
	}
}

func TestDryRunTurnsConfigAppliesIntoDryRuns(t *testing.T) {
	for _, dryRun := range []bool{true, false} {
		var sent *machineapi.ApplyConfigurationRequest
		invoker := func(_ context.Context, _ string, req, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
			sent, _ = req.(*machineapi.ApplyConfigurationRequest)

			return nil
		}
		req := &machineapi.ApplyConfigurationRequest{Mode: machineapi.ApplyConfigurationRequest_NO_REBOOT}

		err := applyDryRun(dryRun)(t.Context(), machineapi.MachineService_ApplyConfiguration_FullMethodName, req, nil, nil, invoker)
		if err != nil {
			t.Fatal(err)
		}

		if sent == nil || sent.GetDryRun() != dryRun {
			t.Errorf("dry run %v: sent %v", dryRun, sent)
		}
	}
}
