package rollout

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// SimpleDrain cordons the node, evicts every pod that a drain moves, and
// waits until those pods are gone. An eviction that a PDB refuses is retried
// per Timeouts.Eviction; when the backoff runs out, or more than one PDB
// covers the pod, the drain stops with a *PDBBlockedError and the node
// cordoned. It never deletes a pod instead.
type SimpleDrain struct{}

// Drain implements Drainer.
func (SimpleDrain) Drain(ctx context.Context, s *Session, node state.Node) error {
	if err := s.Cordon(ctx); err != nil {
		return fmt.Errorf("cordon: %w", err)
	}
	var pods []cluster.Pod
	err := s.Read(ctx, func(ctx context.Context) error {
		var err error
		pods, err = s.Port.Pods(ctx, node.Hostname)

		return err
	})
	if err != nil {
		return fmt.Errorf("list pods: %w", err)
	}
	pods = slices.DeleteFunc(pods, func(p cluster.Pod) bool { return !Evictable(p) })
	if len(pods) == 0 {
		s.Logf("no pods to evict")

		return nil
	}
	evicted := map[string]bool{}
	for _, p := range pods {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.Logf("evict %s", p.Key())
		ok, err := evict(ctx, s, p)
		if err != nil {
			return fmt.Errorf("evict %s: %w", p.Key(), err)
		}
		evicted[p.Key()] = ok
	}

	return s.Wait(ctx, "the evicted pods to be gone", s.Timeouts.Drain, func(ctx context.Context) (bool, string, error) {
		left, err := s.Port.Pods(ctx, node.Hostname)
		if err != nil {
			return false, "", err
		}
		var still []string
		for _, p := range left {
			if evicted[p.Key()] {
				still = append(still, p.Key())
			}
		}
		slices.Sort(still)

		return len(still) == 0, "pods still on the node: " + strings.Join(still, ", "), nil
	})
}

// evict evicts the pod, retrying with backoff while a PDB refuses. It
// reports whether the pod was evicted (false: it was already gone).
func evict(ctx context.Context, s *Session, p cluster.Pod) (bool, error) {
	b := s.Timeouts.Eviction
	delay := b.Initial
	var waited time.Duration
	var pdbs []string
	for {
		var ev cluster.Eviction
		err := s.Change(ctx, func(cctx context.Context) error {
			var err error
			ev, err = s.Port.Evict(cctx, p)

			return err
		})
		if err != nil {
			return false, err
		}
		switch ev.Outcome {
		case cluster.Evicted:
			return true, nil
		case cluster.EvictionGone:
			return false, nil
		case cluster.EvictionMultiplePDBs:
			return false, &PDBBlockedError{Pod: p.Key(), PDBs: pdbsCovering(ctx, s, p, ""), Multiple: true, Message: ev.Message}
		case cluster.EvictionBlocked:
		default:
			return false, errors.New("unknown outcome")
		}
		if pdbs == nil {
			pdbs = pdbsCovering(ctx, s, p, ev.PDB)
		}
		if delay <= 0 || waited >= b.GiveUp {
			return false, &PDBBlockedError{Pod: p.Key(), PDBs: pdbs, Waited: waited, Message: ev.Message}
		}
		s.Logf("  blocked by %s, retry in %s", pdbNames(pdbs), delay)
		if err := s.Sleep(ctx, delay); err != nil {
			return false, err
		}
		waited += delay
		delay = min(2*delay, b.Max)
	}
}

// pdbsCovering names the PDBs whose selector matches the pod. If the
// lookup fails or finds none, it falls back to the PDB the eviction API's
// cause named, if any.
func pdbsCovering(ctx context.Context, s *Session, p cluster.Pod, cause string) []string {
	var pdbs []string
	err := s.Read(ctx, func(ctx context.Context) error {
		var err error
		pdbs, err = s.Port.PDBsCovering(ctx, p)

		return err
	})
	if err != nil {
		s.Logf("  could not list the PodDisruptionBudgets covering %s: %v", p.Key(), err)
	}
	if len(pdbs) > 0 {
		return pdbs
	}
	if cause != "" {
		return []string{cause}
	}

	return []string{}
}

// PDBBlockedError is an eviction that PodDisruptionBudgets refused for
// good. The drain stops and leaves the node cordoned; minos never deletes
// the pod instead.
type PDBBlockedError struct {
	// Pod is the namespace/name of the pod that could not be evicted.
	Pod string
	// PDBs name the budgets that cover the pod. Empty if none was found.
	PDBs []string
	// Multiple means more than one PDB covers the pod, which the eviction
	// API refuses without retrying.
	Multiple bool
	// Waited is how long the drain backed off before it gave up.
	Waited  time.Duration
	Message string
}

func (e *PDBBlockedError) Error() string {
	if e.Multiple {
		return fmt.Sprintf("covered by more than one PodDisruptionBudget (%s), which the eviction API refuses; "+
			"make one PDB cover the pod and run again (node left cordoned)", strings.Join(quoted(e.PDBs), ", "))
	}

	return fmt.Sprintf("blocked by %s, gave up after backing off for %s (node left cordoned): %s",
		pdbNames(e.PDBs), e.Waited, e.Message)
}

func pdbNames(pdbs []string) string {
	switch len(pdbs) {
	case 0:
		return "a PodDisruptionBudget"
	case 1:
		return "PodDisruptionBudget " + quoted(pdbs)[0]
	default:
		return "PodDisruptionBudgets " + strings.Join(quoted(pdbs), ", ")
	}
}

func quoted(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = fmt.Sprintf("%q", s)
	}

	return out
}

// Evictable reports whether a drain evicts the pod. DaemonSet pods stay
// (they would be recreated on the node), as do static pods (owned by the
// Node) and pods that already finished.
func Evictable(p cluster.Pod) bool {
	return !p.OwnedBy(cluster.OwnerDaemonSet) && !p.OwnedBy(cluster.OwnerNode) && p.Phase != cluster.PodSucceeded && p.Phase != cluster.PodFailed
}
