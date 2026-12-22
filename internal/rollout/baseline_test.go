package rollout_test

import (
	"bytes"
	"testing"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
)

// A rerun after a drain that stopped halfway: an evicted pod pinned to the
// cordoned worker still terminates, and still reports Ready, when the
// baseline is taken. It comes back Pending under the same name and can only
// start once the worker is done, so it must not hold up the gate of an
// earlier node.
func TestPodTerminatingAtBaselineDoesNotHoldUpTheGate(t *testing.T) {
	f := healthyCluster()
	f.DryRuns["cp-1"] = cluster.ApplyResult{Mode: cluster.ModeNoReboot}
	terminating := pod("db", "pg-1", worker.Hostname, true, "Cluster")
	terminating.Terminating = true
	f.PodList = append(f.PodList, terminating)
	calls := 0
	f.OnCall = func(f *clustertest.Fake, _ clustertest.Call) {
		// The first call is the baseline; the pod comes back after it.
		if calls++; calls != 2 {
			return
		}
		for i, p := range f.PodList {
			if p.Key() == "db/pg-1" {
				f.PodList[i] = pod("db", "pg-1", "", false, "Cluster")
				f.PodList[i].Phase = "Pending"
			}
		}
	}
	var out bytes.Buffer

	_, err := run(t, t.Context(), f, options(&out))

	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
}
