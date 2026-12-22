package render_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/render"
	"github.com/deepworx/minos/internal/state"
)

func TestMissingTemplateKeyFailsNamingFileAndKey(t *testing.T) {
	_, err := renderFixture(t, map[string]string{
		"patches/all/args.yaml.tpl": `cluster:
  controllerManager:
    extraArgs:
      node-cidr-mask-size-ipv4: "{{ .nodeCIDRMaskSizeIPv4 }}"
`,
	}, render.Options{})

	if err == nil {
		t.Fatal("want error for missing template key")
	}
	for _, want := range []string{"patches/all/args.yaml.tpl", "nodeCIDRMaskSizeIPv4"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

func TestTemplatesReadTheDataFile(t *testing.T) {
	cfgs := mustRender(t, map[string]string{
		"patches/worker/kubelet-ingress.yaml.tpl": `apiVersion: v1alpha1
kind: NetworkRuleConfig
name: kubelet-ingress
portSelector:
  ports:
    - 10250
  protocol: tcp
ingress:
{{- range .podSubnets }}
  - subnet: {{ . }}
{{- end }}
`,
	})

	w := string(byHostname(t, cfgs, "fx-worker-1").Bytes)
	for _, want := range []string{"subnet: 10.244.0.0/16", "subnet: fd00:10:244::/56"} {
		if !strings.Contains(w, want) {
			t.Errorf("worker config lacks %q", want)
		}
	}
}

func TestPatchLayersApplyAllThenRoleThenNode(t *testing.T) {
	cfgs := mustRender(t, map[string]string{
		"patches/all/sysfs.yaml": `machine:
  sysfs:
    a: all
    b: all
    c: all
`,
		"patches/controlplane/sysfs.yaml": `machine:
  sysfs:
    b: role
    c: role
`,
		"patches/nodes/fx-cp-1/sysfs.yaml": `machine:
  sysfs:
    c: node
`,
	})

	got := byHostname(t, cfgs, "fx-cp-1").Config.Machine().Sysfs()
	want := map[string]string{"a": "all", "b": "role", "c": "node"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("sysfs %s = %q, want %q", k, got[k], v)
		}
	}
	if w := byHostname(t, cfgs, "fx-worker-1").Config.Machine().Sysfs(); w["b"] != "all" || w["c"] != "all" {
		t.Errorf("worker got control-plane or node patches: %v", w)
	}
}

func TestNodePatchDirWithoutDeclaredNodeFails(t *testing.T) {
	_, err := renderFixture(t, map[string]string{
		"patches/nodes/fx-typo/sysfs.yaml": "machine:\n  sysfs:\n    a: b\n",
	}, render.Options{})

	if err == nil || !strings.Contains(err.Error(), "fx-typo") {
		t.Fatalf("want error naming fx-typo, got %v", err)
	}
}

func TestContractFollowsDeclaredTalosVersion(t *testing.T) {
	data := strings.Replace(baseFixture["data.yaml"], "v1.13.12", "v1.11.6", 1)
	cfgs := mustRender(t, map[string]string{"data.yaml": data})

	cp := byHostname(t, cfgs, "fx-cp-1")
	raw := cp.Config.RawV1Alpha1()
	if raw.MachineConfig.MachineInstall.InstallGrubUseUKICmdline != nil {
		t.Error("v1.11 contract must not set machine.install.grubUseUKICmdline")
	}
	if strings.Contains(string(cp.Bytes), "kind: HostnameConfig") {
		t.Error("v1.11 contract must not generate a HostnameConfig document")
	}
	if !strings.HasSuffix(raw.MachineConfig.MachineInstall.InstallImage, ":v1.11.6") {
		t.Errorf("installer image %q does not follow the declared version", raw.MachineConfig.MachineInstall.InstallImage)
	}

	current := byHostname(t, mustRender(t, nil), "fx-cp-1")
	if !strings.Contains(string(current.Bytes), "kind: HostnameConfig") {
		t.Error("v1.13 contract must generate a HostnameConfig document")
	}
}

func TestTalos114RendersWithTheTalos114Contract(t *testing.T) {
	data := strings.Replace(baseFixture["data.yaml"], "v1.13.12", "v1.14.8", 1)
	// The 1.14 contract moves .cluster.network into a KubeNetworkConfig
	// document, which a v1alpha1 network patch collides with.
	cfgs := mustRender(t, map[string]string{"data.yaml": data, "patches/all/cni.yaml": ""})
	cp := string(byHostname(t, cfgs, "fx-cp-1").Bytes)

	for _, kind := range []string{"SecurityProfileConfig", "FilesystemTrimConfig"} {
		if !strings.Contains(cp, "kind: "+kind+"\n") {
			t.Errorf("v1.14 contract must generate a %s document", kind)
		}
	}
	for _, cfg := range cfgs {
		install := cfg.Config.RawV1Alpha1().MachineConfig.MachineInstall
		if install == nil {
			t.Fatalf("%s: no .machine.install", cfg.Node.Hostname)
		}
		if !strings.HasSuffix(install.InstallImage, ":v1.14.8") || install.InstallDisk != "/dev/sda" {
			t.Errorf("%s: install image %q disk %q", cfg.Node.Hostname, install.InstallImage, install.InstallDisk)
		}
		if install.InstallWipe == nil || *install.InstallWipe || !install.GrubUseUKICmdline() {
			t.Errorf("%s: install must keep the 1.13 defaults wipe: false, grubUseUKICmdline: true", cfg.Node.Hostname)
		}
	}
}

func TestTalos114RefusesV1Alpha1PatchesThatCollideWithItsDocuments(t *testing.T) {
	data := strings.Replace(baseFixture["data.yaml"], "v1.13.12", "v1.14.8", 1)
	_, err := renderFixture(t, map[string]string{"data.yaml": data}, render.Options{})

	if err == nil || !strings.Contains(err.Error(), "KubeNetworkConfig") {
		t.Fatalf("want a KubeNetworkConfig conflict for the v1alpha1 cni patch, got %v", err)
	}
}

func TestUnsupportedTalosVersionIsRefused(t *testing.T) {
	for _, version := range []string{"v1.15.0", "v2.0.0", "v1.10.7"} {
		t.Run(version, func(t *testing.T) {
			data := strings.Replace(baseFixture["data.yaml"], "v1.13.12", version, 1)
			_, err := renderFixture(t, map[string]string{"data.yaml": data}, render.Options{})
			if err == nil || !strings.Contains(err.Error(), "not supported") {
				t.Fatalf("want unsupported-version error, got %v", err)
			}
		})
	}
}

func TestWorkerConfigsCarryNoControlPlaneKeys(t *testing.T) {
	b := testBundle(t)
	cfgs := mustRender(t, nil)
	worker := string(byHostname(t, cfgs, "fx-worker-1").Bytes)
	controlPlane := string(byHostname(t, cfgs, "fx-cp-1").Bytes)

	controlPlaneOnly := map[string][]byte{
		"etcd CA key":                b.Certs.Etcd.Key,
		"etcd CA certificate":        b.Certs.Etcd.Crt,
		"kubernetes CA key":          b.Certs.K8s.Key,
		"aggregator CA key":          b.Certs.K8sAggregator.Key,
		"aggregator CA certificate":  b.Certs.K8sAggregator.Crt,
		"service account key":        b.Certs.K8sServiceAccount.Key,
		"OS CA key":                  b.Certs.OS.Key,
		"secretbox encryption value": []byte(b.Secrets.SecretboxEncryptionSecret),
	}
	for name, secret := range controlPlaneOnly {
		if len(secret) == 0 {
			t.Fatalf("bundle has no %s", name)
		}
		if contains(worker, secret) {
			t.Errorf("worker config carries the %s", name)
		}
		if !contains(controlPlane, secret) {
			t.Errorf("control-plane config lacks the %s", name)
		}
	}
	if !contains(worker, b.Certs.K8s.Crt) {
		t.Error("worker config lacks the kubernetes CA certificate")
	}
}

func contains(encoded string, secret []byte) bool {
	return strings.Contains(encoded, base64.StdEncoding.EncodeToString(secret)) ||
		strings.Contains(encoded, string(secret))
}

func TestTwoRendersAreByteIdentical(t *testing.T) {
	dir := writeFixture(t, map[string]string{
		"patches/all/sysfs.yaml":    "machine:\n  sysfs:\n    z: \"1\"\n    a: \"2\"\n    m: \"3\"\n",
		"patches/all/labels.yaml":   "machine:\n  nodeLabels:\n    z: \"1\"\n    a: \"2\"\n",
		"patches/all/volume.yaml":   "apiVersion: v1alpha1\nkind: VolumeConfig\nname: EPHEMERAL\nprovisioning:\n  grow: true\n",
		"patches/all/hostname.yaml": "apiVersion: v1alpha1\nkind: HostnameConfig\nauto: off\n",
		"patches/worker/rules.yaml": "apiVersion: v1alpha1\nkind: NetworkDefaultActionConfig\ningress: block\n",
	})
	first := renderDir(t, dir)
	second := renderDir(t, dir)

	for i := range first {
		if !bytes.Equal(first[i].Bytes, second[i].Bytes) {
			t.Errorf("%s: renders differ", first[i].Node.Hostname)
		}
	}
}

func TestInstallerImageMatchesKnownSchematicID(t *testing.T) {
	const want = "factory.talos.dev/metal-installer-secureboot/" +
		"db25cf4ef128809f6d6d7a6c2a71ce9c96fbe7a11beea91884756ed74d0464d3:v1.13.12"

	for _, c := range mustRender(t, nil) {
		if got := c.Config.Machine().Install().Image(); got != want {
			t.Errorf("%s: installer image = %s, want %s", c.Node.Hostname, got, want)
		}
	}
}

func TestNodesOptionLimitsTheRender(t *testing.T) {
	cfgs, err := renderFixture(t, nil, render.Options{Nodes: []string{"fx-worker-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfgs) != 1 || cfgs[0].Node.Hostname != "fx-worker-1" {
		t.Fatalf("want only fx-worker-1, got %d configs", len(cfgs))
	}

	if _, err := renderFixture(t, nil, render.Options{Nodes: []string{"fx-nope"}}); err == nil {
		t.Error("want error for an unknown node")
	}
}

func TestInvalidConfigFailsStrictMetalValidation(t *testing.T) {
	_, err := renderFixture(t, map[string]string{"patches/all/install.yaml": ""}, render.Options{})

	if err == nil || !strings.Contains(err.Error(), "metal") {
		t.Fatalf("want a metal validation error for a config without install disk, got %v", err)
	}
}

func TestFieldsDeprecatedByMachineryStillRender(t *testing.T) {
	cfgs := mustRender(t, map[string]string{
		"patches/controlplane/files.yaml": `machine:
  files:
    - content: x
      permissions: 0o644
      path: /var/etc/fx/x.yaml
      op: create
`,
		"patches/all/runtime-spec.yaml": `machine:
  baseRuntimeSpecOverrides:
    process:
      rlimits:
        - type: RLIMIT_NOFILE
          hard: 1024
          soft: 1024
`,
	})

	if !strings.Contains(string(byHostname(t, cfgs, "fx-cp-1").Bytes), "path: /var/etc/fx/x.yaml") {
		t.Error("control plane config lacks the deprecated machine.files entry")
	}
}

func TestValidationWarningsStillFail(t *testing.T) {
	_, err := renderFixture(t, map[string]string{
		"patches/all/cidr.yaml": `machine:
  network:
    interfaces:
      - interface: eth0
        cidr: 192.0.2.10/24
`,
	}, render.Options{})

	if err == nil || !strings.Contains(err.Error(), "cidr is deprecated") {
		t.Fatalf("want the cidr deprecation warning as an error, got %v", err)
	}
}

func renderDir(t *testing.T, dir string) []render.NodeConfig {
	t.Helper()
	cluster, err := state.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfgs, err := render.Render(cluster, testBundle(t), render.Options{})
	if err != nil {
		t.Fatal(err)
	}

	return cfgs
}
