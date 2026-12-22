package confdiff_test

import (
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/confdiff"
)

const cpPlain = `version: v1alpha1
machine:
  type: controlplane
  nodeLabels:
    talos: "true"
  install:
    disk: /dev/sda
---
apiVersion: v1alpha1
kind: HostnameConfig
auto: 'off'
hostname: fx-cp-1
`

// Same content as cpPlain with the Talos encoder's formatting: 4-space
// indent, other key and document order, other quoting.
const cpEncoded = `apiVersion: v1alpha1
kind: HostnameConfig
hostname: fx-cp-1
auto: "off"
---
machine:
    install:
        disk: /dev/sda
    nodeLabels:
        talos: 'true'
    type: controlplane
version: v1alpha1
`

func TestDiffIgnoresFormatting(t *testing.T) {
	diffs, err := confdiff.Diff(confdiff.Tree{"fx/fx-cp-1": []byte(cpPlain)}, confdiff.Tree{"fx/fx-cp-1": []byte(cpEncoded)})
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 0 {
		t.Errorf("want no differences, got %+v", diffs)
	}
}

func TestDiffListsChangesPerNodeAndPath(t *testing.T) {
	changed := strings.Replace(cpEncoded, "disk: /dev/sda", "disk: /dev/nvme0n1", 1)
	changed = strings.Replace(changed, "auto: \"off\"\n", "", 1)

	diffs, err := confdiff.Diff(confdiff.Tree{"fx/fx-cp-1": []byte(cpPlain)}, confdiff.Tree{"fx/fx-cp-1": []byte(changed)})
	if err != nil {
		t.Fatal(err)
	}

	want := []confdiff.NodeDiff{{Node: "fx/fx-cp-1", Changes: []confdiff.Change{
		{Path: "HostnameConfig/auto", Old: `"off"`, New: confdiff.Absent},
		{Path: "v1alpha1/machine/install/disk", Old: `"/dev/sda"`, New: `"/dev/nvme0n1"`},
	}}}
	assertDiffs(t, diffs, want)
}

func TestDiffReportsMissingNodesAndDocuments(t *testing.T) {
	withVolume := cpEncoded + "---\napiVersion: v1alpha1\nkind: VolumeConfig\nname: EPHEMERAL\nprovisioning:\n  grow: true\n"
	old := confdiff.Tree{"fx/fx-cp-1": []byte(cpPlain), "fx/fx-worker-1": []byte(cpPlain)}
	new := confdiff.Tree{"fx/fx-cp-1": []byte(withVolume), "fx/fx-cp-2": []byte(cpEncoded)}

	diffs, err := confdiff.Diff(old, new)
	if err != nil {
		t.Fatal(err)
	}

	want := []confdiff.NodeDiff{
		{Node: "fx/fx-cp-1", Changes: []confdiff.Change{
			{Path: "VolumeConfig/EPHEMERAL/apiVersion", Old: confdiff.Absent, New: `"v1alpha1"`},
			{Path: "VolumeConfig/EPHEMERAL/kind", Old: confdiff.Absent, New: `"VolumeConfig"`},
			{Path: "VolumeConfig/EPHEMERAL/name", Old: confdiff.Absent, New: `"EPHEMERAL"`},
			{Path: "VolumeConfig/EPHEMERAL/provisioning/grow", Old: confdiff.Absent, New: "true"},
		}},
		{Node: "fx/fx-cp-2", Changes: []confdiff.Change{{Path: confdiff.FilePath, Old: confdiff.Absent, New: "present"}}},
		{Node: "fx/fx-worker-1", Changes: []confdiff.Change{{Path: confdiff.FilePath, Old: "present", New: confdiff.Absent}}},
	}
	assertDiffs(t, diffs, want)
}

func TestDiffRedactsSecretValues(t *testing.T) {
	old := "version: v1alpha1\nmachine:\n  token: aaaa\n  ca:\n    crt: Y3J0\n    key: a2V5\n"
	new := "version: v1alpha1\nmachine:\n  token: bbbb\n  ca:\n    crt: Y3J0Mg==\n    key: a2V5Mg==\n"

	diffs, err := confdiff.Diff(confdiff.Tree{"fx/n": []byte(old)}, confdiff.Tree{"fx/n": []byte(new)})
	if err != nil {
		t.Fatal(err)
	}

	if len(diffs) != 1 || len(diffs[0].Changes) != 3 {
		t.Fatalf("want 3 changes on one node, got %+v", diffs)
	}
	for _, c := range diffs[0].Changes {
		secret := !strings.HasSuffix(c.Path, "/crt")
		for _, v := range []string{c.Old, c.New} {
			if secret && (strings.Contains(v, "aaaa") || strings.Contains(v, "bbbb") || strings.Contains(v, "a2V5")) {
				t.Errorf("%s: secret value shown: %s", c.Path, v)
			}
			if secret && !strings.HasPrefix(v, "redacted sha256:") {
				t.Errorf("%s: want a redacted fingerprint, got %s", c.Path, v)
			}
		}
		if c.Old == c.New {
			t.Errorf("%s: redaction hides that the values differ: %s", c.Path, c.Old)
		}
	}
}

func assertDiffs(t *testing.T, got, want []confdiff.NodeDiff) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d node diffs, want %d:\n got %+v\nwant %+v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i].Node != want[i].Node {
			t.Errorf("node %d = %s, want %s", i, got[i].Node, want[i].Node)
			continue
		}
		if len(got[i].Changes) != len(want[i].Changes) {
			t.Errorf("%s: got changes %+v, want %+v", want[i].Node, got[i].Changes, want[i].Changes)
			continue
		}
		for j := range want[i].Changes {
			if got[i].Changes[j] != want[i].Changes[j] {
				t.Errorf("%s change %d = %+v, want %+v", want[i].Node, j, got[i].Changes[j], want[i].Changes[j])
			}
		}
	}
}
