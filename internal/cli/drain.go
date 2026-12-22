package cli

import (
	"fmt"

	"github.com/deepworx/minos/internal/rollout"
)

// drainHelp explains the drain and records the eviction backoff.
func drainHelp(t rollout.Timeouts) string {
	b := t.Eviction

	return "Drain: cordon the node, evict its pods through the eviction API (not\n" +
		"DaemonSet or static pods) and wait until they are gone. An eviction that a\n" +
		"PodDisruptionBudget refuses (HTTP 429) is retried with exponential backoff,\n" +
		fmt.Sprintf("per pod: first retry after %s, doubling up to %s, giving up after %s\n", b.Initial, b.Max, b.GiveUp) +
		"of waiting. Then the rollout stops, the node stays cordoned and the error\n" +
		"names the blocking PDB. A pod covered by more than one PDB, which the\n" +
		"eviction API always refuses, stops the rollout at once. Pods are never\n" +
		"deleted instead of evicted.\n\n"
}
