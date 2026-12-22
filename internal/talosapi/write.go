package talosapi

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

var _ cluster.Port = (*Adapter)(nil)

// Apply implements cluster.Port. It never sends Talos' zero mode (REBOOT)
// by accident: ModeUnknown is an error.
func (a *Adapter) Apply(ctx context.Context, node state.Node, config []byte, mode cluster.ApplyMode) (cluster.ApplyResult, error) {
	var m machineapi.ApplyConfigurationRequest_Mode
	switch mode {
	case cluster.ModeNoReboot:
		m = machineapi.ApplyConfigurationRequest_NO_REBOOT
	case cluster.ModeReboot:
		m = machineapi.ApplyConfigurationRequest_REBOOT
	case cluster.ModeStaged:
		m = machineapi.ApplyConfigurationRequest_STAGED
	default:
		return cluster.ApplyResult{}, fmt.Errorf("apply: refusing mode %s", mode)
	}
	resp, err := a.talos.ApplyConfiguration(client.WithNode(ctx, node.Address), &machineapi.ApplyConfigurationRequest{
		Data: config,
		Mode: m,
	})
	if err != nil {
		return cluster.ApplyResult{}, fmt.Errorf("apply: %w", err)
	}
	if len(resp.GetMessages()) != 1 {
		return cluster.ApplyResult{}, fmt.Errorf("apply: %d replies, want 1", len(resp.GetMessages()))
	}

	return cluster.ApplyResult{Mode: mode, Changed: true, Diff: resp.GetMessages()[0].GetModeDetails()}, nil
}

// Cordon implements cluster.Port.
func (a *Adapter) Cordon(ctx context.Context, nodeName string) error {
	return a.setUnschedulable(ctx, nodeName, true)
}

// Uncordon implements cluster.Port.
func (a *Adapter) Uncordon(ctx context.Context, nodeName string) error {
	return a.setUnschedulable(ctx, nodeName, false)
}

func (a *Adapter) setUnschedulable(ctx context.Context, nodeName string, on bool) error {
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return err
	}
	patch := fmt.Appendf(nil, `{"spec":{"unschedulable":%t}}`, on)
	_, err = kc.CoreV1().Nodes().Patch(ctx, nodeName, types.StrategicMergePatchType, patch, metav1.PatchOptions{})

	return transient(ctx, err)
}

// Evict implements cluster.Port with one call to the eviction API.
func (a *Adapter) Evict(ctx context.Context, pod cluster.Pod) (cluster.Eviction, error) {
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return cluster.Eviction{}, err
	}
	err = kc.CoreV1().Pods(pod.Namespace).EvictV1(ctx, &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{Namespace: pod.Namespace, Name: pod.Name},
	})

	ev, err := evictionOutcome(err)

	return ev, transient(ctx, err)
}

// multiplePDBs is the eviction API's 500 for a pod that more than one PDB
// covers.
const multiplePDBs = "more than one PodDisruptionBudget"

// pdbCause matches the PDB name in the eviction API's 429 cause, e.g. "The
// disruption budget coredns needs 1 healthy pods and has 1 currently".
var pdbCause = regexp.MustCompile(`^The disruption budget (\S+) `)

func evictionOutcome(err error) (cluster.Eviction, error) {
	switch {
	case err == nil:
		return cluster.Eviction{Outcome: cluster.Evicted}, nil
	case apierrors.IsNotFound(err):
		return cluster.Eviction{Outcome: cluster.EvictionGone}, nil
	case apierrors.IsTooManyRequests(err):
		ev := cluster.Eviction{Outcome: cluster.EvictionBlocked, Message: err.Error()}
		var st apierrors.APIStatus
		if errors.As(err, &st) && st.Status().Details != nil {
			for _, c := range st.Status().Details.Causes {
				if c.Type != policyv1.DisruptionBudgetCause {
					continue
				}
				ev.Message = c.Message
				if m := pdbCause.FindStringSubmatch(c.Message); m != nil {
					ev.PDB = m[1]
				}
			}
		}

		return ev, nil
	case apierrors.IsInternalError(err) && strings.Contains(err.Error(), multiplePDBs):
		return cluster.Eviction{Outcome: cluster.EvictionMultiplePDBs, Message: err.Error()}, nil
	default:
		return cluster.Eviction{}, err
	}
}
