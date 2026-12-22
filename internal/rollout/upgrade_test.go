package rollout_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
)

const (
	targetImage = "factory.talos.dev/metal-installer-secureboot/new-schematic:v1.13.13"
	oldImage    = "factory.talos.dev/metal-installer-secureboot/old-schematic:v1.13.12"
)

var (
	targetInstaller = cluster.Installer{Version: "v1.13.13", SchematicID: "new-schematic"}
	oldInstaller    = cluster.Installer{Version: "v1.13.12", SchematicID: "old-schematic"}
)

// clusterToUpgrade is a healthy cluster whose nodes all run oldImage.
func clusterToUpgrade() *clustertest.Fake {
	f := healthyCluster()
	f.Installers = map[string]cluster.Installer{}
	for _, n := range []string{cp1.Hostname, cp2.Hostname, worker.Hostname} {
		f.Installers[n] = oldInstaller
	}

	return f
}

func upgrade(t *testing.T, f *clustertest.Fake, opts rollout.Options) (rollout.Report, error) {
	t.Helper()

	return rollout.Run(t.Context(), f, rollout.Upgrade{Image: targetImage, Target: targetInstaller}, targets(), opts)
}

func installs(calls []clustertest.Call) []string {
	var images []string
	for _, c := range calls {
		if c.Method == "InstallUpgrade" {
			images = append(images, c.Node+" "+c.Image)
		}
	}

	return images
}

func TestUpgradeDrainsInstallsTheImageAndRebootsEachNode(t *testing.T) {
	f := clusterToUpgrade()
	var out bytes.Buffer

	_, err := upgrade(t, f, options(&out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	want := []string{"cp-1 " + targetImage, "cp-2 " + targetImage, "w-1 " + targetImage}
	if got := installs(f.Calls()); !slices.Equal(got, want) {
		t.Errorf("installs %v, want %v", got, want)
	}
	wantSteps := []string{"RunningInstaller", "BootID", "NodeCordoned", "Cordon", "Pods", "Evict", "Pods", "InstallUpgrade", "Reboot", "BootID", "NodeReady", "Uncordon"}
	if got := methodsFor(f.Calls(), worker.Hostname, false); !slices.Equal(got, wantSteps) {
		t.Errorf("w-1 steps %v, want %v", got, wantSteps)
	}
	for n, inst := range f.Installers {
		if inst != targetInstaller {
			t.Errorf("%s runs %+v after the upgrade", n, inst)
		}
	}
}

func TestUpgradeSkipsNodesOnTheTargetInstaller(t *testing.T) {
	f := clusterToUpgrade()
	f.Installers[cp2.Hostname] = cluster.Installer{Version: "1.13.13", SchematicID: targetInstaller.SchematicID}
	f.Installers[worker.Hostname] = cluster.Installer{Version: targetInstaller.Version, SchematicID: "other-schematic"}
	var out bytes.Buffer

	rep, err := upgrade(t, f, options(&out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	if got := methodsFor(f.Calls(), cp2.Hostname, false); !slices.Equal(got, verifiedOnly("RunningInstaller", true)) {
		t.Errorf("cp-2 calls %v, want only the installer read and the verification", got)
	}
	if rep[1].State != rollout.UpToDate {
		t.Errorf("cp-2 state %s", rep[1])
	}
	want := []string{"cp-1 " + targetImage, "w-1 " + targetImage}
	if got := installs(f.Calls()); !slices.Equal(got, want) {
		t.Errorf("installs %v, want %v: a schematic change alone must upgrade", got, want)
	}
}

func TestRerunOfAnInterruptedUpgradeResumesAtTheFirstNodeNotDone(t *testing.T) {
	f := clusterToUpgrade()
	f.PodList = append(f.PodList, pod("app", "db-1", cp2.Hostname, true, "StatefulSet"))
	f.Blocks = map[string]clustertest.Block{"app/db-1": {Times: clustertest.Forever, Cause: "db"}}
	var out bytes.Buffer

	if _, err := upgrade(t, f, options(&out)); err == nil {
		t.Fatal("first run: want the drain of cp-2 to stop the rollout")
	}
	if got := installs(f.Calls()); !slices.Equal(got, []string{"cp-1 " + targetImage}) {
		t.Fatalf("first run installed %v, want only cp-1", got)
	}

	delete(f.Blocks, "app/db-1")
	first := len(f.Calls())
	rep, err := upgrade(t, f, options(&out))
	if err != nil {
		t.Fatalf("rerun: %v\n%s", err, out.String())
	}

	rerun := f.Calls()[first:]
	if got := methodsFor(rerun, cp1.Hostname, false); !slices.Equal(got, verifiedOnly("RunningInstaller", true)) {
		t.Errorf("rerun touched the upgraded cp-1 with %v", got)
	}
	if rep[0].State != rollout.UpToDate {
		t.Errorf("rerun cp-1 state %s", rep[0])
	}
	want := []string{"cp-2 " + targetImage, "w-1 " + targetImage}
	if got := installs(rerun); !slices.Equal(got, want) {
		t.Errorf("rerun installed %v, want %v", got, want)
	}
	if !f.Cordoned[cp2.Hostname] {
		t.Error("rerun uncordoned cp-2, which the first run left cordoned")
	}
}

func TestRerunOfAnInterruptedApplyResumesAtTheFirstNodeNotDone(t *testing.T) {
	f := healthyCluster()
	f.PodList = append(f.PodList, pod("app", "db-1", cp2.Hostname, true, "StatefulSet"))
	f.Blocks = map[string]clustertest.Block{"app/db-1": {Times: clustertest.Forever, Cause: "db"}}
	var out bytes.Buffer

	if _, err := run(t, t.Context(), f, options(&out)); err == nil {
		t.Fatal("first run: want the drain of cp-2 to stop the rollout")
	}

	delete(f.Blocks, "app/db-1")
	first := len(f.Calls())
	if _, err := run(t, t.Context(), f, options(&out)); err != nil {
		t.Fatalf("rerun: %v\n%s", err, out.String())
	}

	rerun := f.Calls()[first:]
	if got := methodsFor(rerun, cp1.Hostname, false); !slices.Equal(got, verifiedOnly("DryRunApply", true)) {
		t.Errorf("rerun touched the applied cp-1 with %v", got)
	}
	if got := nodesOf(rerun, "Apply"); !slices.Equal(got, []string{"cp-2", "w-1"}) {
		t.Errorf("rerun applied %v, want cp-2 then w-1", got)
	}
}

// verifiedOnly are the calls for a node that decide finds up to date: the
// decision, then the gate without the reboot, and nothing that changes it.
func verifiedOnly(decide string, controlPlane bool) []string {
	calls := []string{decide, "NodeCordoned", "NodeReady"}
	if controlPlane {
		calls = append(calls, "StaticPods", "APIServerReady")
	}

	return calls
}

// upgradeLeavingCP2NotReady runs an upgrade in which cp-2 never becomes
// Ready after its reboot, so the gate stops the rollout with cp-2 upgraded
// and cordoned.
func upgradeLeavingCP2NotReady(t *testing.T) *clustertest.Fake {
	t.Helper()
	f := clusterToUpgrade()
	f.OnCall = func(f *clustertest.Fake, c clustertest.Call) {
		if c.Method == "Reboot" && c.Node == cp2.Hostname {
			f.Ready[cp2.Hostname] = false
		}
	}
	var out bytes.Buffer
	_, err := upgrade(t, f, options(&out))
	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != cp2.Hostname {
		t.Fatalf("first run: want a timeout on cp-2, got %v", err)
	}
	f.OnCall = nil

	return f
}

func TestRerunStopsAtAnUpToDateNodeThatIsNotHealthy(t *testing.T) {
	f := upgradeLeavingCP2NotReady(t)
	f.Cordoned[cp2.Hostname] = false // uncordoned by hand, still not Ready
	first := len(f.Calls())
	var out bytes.Buffer

	rep, err := upgrade(t, f, options(&out))

	var te *rollout.TimeoutError
	if !errors.As(err, &te) || te.Node != cp2.Hostname || te.Waiting != "node Ready" {
		t.Fatalf("rerun: want a node Ready timeout on cp-2, got %v", err)
	}
	if touched(f.Calls()[first:], worker.Hostname) {
		t.Error("rerun touched w-1 after the unhealthy cp-2")
	}
	if rep[1].State != rollout.UpToDate {
		t.Errorf("cp-2 state %s", rep[1])
	}
}

func TestRerunStopsAtAnUpToDateNodeLeftCordoned(t *testing.T) {
	f := upgradeLeavingCP2NotReady(t)
	f.Ready[cp2.Hostname] = true
	first := len(f.Calls())
	var out bytes.Buffer

	_, err := upgrade(t, f, options(&out))

	if err == nil || !strings.Contains(err.Error(), "cp-2") || !strings.Contains(err.Error(), "cordoned") {
		t.Fatalf("rerun: want a stop at the cordoned cp-2, got %v", err)
	}
	rerun := f.Calls()[first:]
	if got := nodesOf(rerun, "Uncordon"); len(got) != 0 {
		t.Errorf("rerun uncordoned %v, a node this run did not cordon", got)
	}
	if touched(rerun, worker.Hostname) {
		t.Error("rerun touched w-1 after the cordoned cp-2")
	}
}

func TestFailedInstallStopsWithTheNodeCordonedAndNotRebooted(t *testing.T) {
	f := clusterToUpgrade()
	f.InstallErrs = map[string]error{cp1.Hostname: errors.New("pull failed")}
	var out bytes.Buffer

	rep, err := upgrade(t, f, options(&out))

	if err == nil {
		t.Fatal("want the failed install to stop the rollout")
	}
	if got := nodesOf(f.Calls(), "Reboot"); len(got) != 0 {
		t.Errorf("rebooted %v after a failed install", got)
	}
	if !rep[0].Cordoned || touched(f.Calls(), cp2.Hostname) {
		t.Errorf("want cp-1 left cordoned and cp-2 untouched, got %s", rep[0])
	}
}
