package cli_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepworx/minos/internal/cli"
	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/cluster/clustertest"
	"github.com/deepworx/minos/internal/rollout"
)

// fxImage is the installer image the render computes for the fx fixture:
// its empty schematic and its declared Talos version, secure boot.
const fxImage = "factory.talos.dev/metal-installer-secureboot/" +
	"376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba:v1.13.12"

func fxToUpgrade() *clustertest.Fake {
	f := healthyFx()
	old := cluster.Installer{Version: "v1.13.11", SchematicID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba"}
	f.Installers = map[string]cluster.Installer{"fx-cp-1": old, "fx-worker-1": old}

	return f
}

func runUpgrade(t *testing.T, fake *clustertest.Fake, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	timeouts := rollout.Timeouts{
		Poll: time.Millisecond, Step: time.Second, Install: time.Second, Drain: 50 * time.Millisecond,
		Reboot: 50 * time.Millisecond, NodeReady: 50 * time.Millisecond, ControlPlane: 50 * time.Millisecond,
		Pods: 50 * time.Millisecond,
	}
	cmd := cli.NewUpgradeCommand(fake, timeouts)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()

	return out.String(), err
}

func installed(fake *clustertest.Fake) []string {
	var images []string
	for _, c := range fake.Calls() {
		if c.Method == "InstallUpgrade" {
			images = append(images, c.Node+" "+c.Image)
		}
	}

	return images
}

func TestUpgradeInstallsTheRenderedInstallerImage(t *testing.T) {
	root := writeRoot(t)
	fake := fxToUpgrade()

	out, err := runUpgrade(t, fake, "", "fx", "--root", root, "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	want := []string{"fx-cp-1 " + fxImage, "fx-worker-1 " + fxImage}
	if got := installed(fake); !slices.Equal(got, want) {
		t.Errorf("installed %v, want %v", got, want)
	}
	if got := applied(fake); len(got) != 0 {
		t.Errorf("upgrade applied configs to %v", got)
	}
}

func TestUpgradeSkipsNodesOnTheTargetAndAsksBeforeTheOthers(t *testing.T) {
	root := writeRoot(t)
	fake := fxToUpgrade()
	fake.Installers["fx-cp-1"] = cluster.Installer{Version: "v1.13.12", SchematicID: "376567988ad370138ad8b2698212367b8edcb69b5fd68c80be1f2ec7d603b4ba"}

	out, err := runUpgrade(t, fake, "y\n", "fx", "--root", root)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	if strings.Contains(out, "fx-cp-1? [y/N]") || !strings.Contains(out, "upgrade fx-worker-1? [y/N]") {
		t.Errorf("want a prompt for fx-worker-1 only:\n%s", out)
	}
	if got := installed(fake); !slices.Equal(got, []string{"fx-worker-1 " + fxImage}) {
		t.Errorf("installed %v", got)
	}
}

func TestUpgradeNodesFlagLimitsTheRollout(t *testing.T) {
	root := writeRoot(t)
	fake := fxToUpgrade()

	out, err := runUpgrade(t, fake, "", "fx", "--root", root, "--yes", "--nodes", "fx-worker-1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	if got := installed(fake); !slices.Equal(got, []string{"fx-worker-1 " + fxImage}) {
		t.Errorf("installed %v", got)
	}
}

func TestUpgradeHelpRecordsTheFlagsAndTimeouts(t *testing.T) {
	var out bytes.Buffer
	cmd := cli.NewRootCommand("dev")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"upgrade", "--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"--yes", "--nodes", "--root", "install and reboot call         15m0s",
		"first retry after 5s, doubling up to 2m0s, giving up after 10m0s",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "--force-drain") {
		t.Errorf("help offers --force-drain, though every upgrade drains:\n%s", out.String())
	}
}

func TestUpgradeRefusesForceDrain(t *testing.T) {
	root := writeRoot(t)

	if _, err := runUpgrade(t, fxToUpgrade(), "", "fx", "--root", root, "--yes", "--force-drain"); err == nil {
		t.Fatal("want an unknown-flag error for --force-drain")
	}
}
