// Package render turns a cluster's declared state and its secrets bundle into
// one Talos machine config per node.
//
// Per node: machinery base under the declared Talos version's contract, with
// the control-plane or worker subset of the secrets → installer image from the
// schematic → patch layers all → role → node (strategic merge) → strict
// validation for metal → deterministic encoding.
package render

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	coreconfig "github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/configpatcher"
	"github.com/siderolabs/talos/pkg/machinery/config/encoder"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/config/machine"
	"github.com/siderolabs/talos/pkg/machinery/config/types/v1alpha1"
	"github.com/siderolabs/talos/pkg/machinery/config/validation"

	"github.com/deepworx/minos/internal/state"
)

// Options tune a render.
type Options struct {
	// Nodes limits the render to these hostnames. Empty renders every node.
	Nodes []string
}

// NodeConfig is the rendered machine config of one node.
type NodeConfig struct {
	Node   state.Node
	Config coreconfig.Provider
	Bytes  []byte
}

// Render renders the machine configs of the cluster's nodes, in declaration
// order.
func Render(c *state.Cluster, b *secrets.Bundle, opts Options) ([]NodeConfig, error) {
	contract, err := Contract(c.Data.TalosVersion)
	if err != nil {
		return nil, err
	}
	nodes, err := selectNodes(c.Nodes, opts.Nodes)
	if err != nil {
		return nil, err
	}
	if err := checkNodePatchDirs(c); err != nil {
		return nil, err
	}
	input, err := newInput(c, b, contract)
	if err != nil {
		return nil, err
	}
	image, err := InstallerImage(c)
	if err != nil {
		return nil, err
	}

	layers := map[string][]configpatcher.Patch{}
	for _, layer := range []string{"all", string(state.RoleControlPlane), string(state.RoleWorker)} {
		if layers[layer], err = loadLayer(c, filepath.Join(state.PatchesDir, layer)); err != nil {
			return nil, err
		}
	}

	out := make([]NodeConfig, 0, len(nodes))
	for _, n := range nodes {
		nodePatches, err := loadLayer(c, filepath.Join(state.PatchesDir, "nodes", n.Hostname))
		if err != nil {
			return nil, err
		}
		patches := slices.Concat(layers["all"], layers[string(n.Role)], nodePatches)
		nc, err := renderNode(input, n, image, patches)
		if err != nil {
			return nil, fmt.Errorf("node %s: %w", n.Hostname, err)
		}
		out = append(out, nc)
	}

	return out, nil
}

func renderNode(input interface {
	Config(machine.Type) (coreconfig.Provider, error)
}, n state.Node, image string, patches []configpatcher.Patch,
) (NodeConfig, error) {
	machineType := machine.TypeWorker
	if n.Role == state.RoleControlPlane {
		machineType = machine.TypeControlPlane
	}
	base, err := input.Config(machineType)
	if err != nil {
		return NodeConfig{}, err
	}
	mc := base.RawV1Alpha1().MachineConfig
	if mc.MachineInstall == nil {
		mc.MachineInstall = legacyInstallDefaults()
	}
	mc.MachineInstall.InstallImage = image

	patched, err := configpatcher.Apply(configpatcher.WithConfig(base), patches)
	if err != nil {
		return NodeConfig{}, fmt.Errorf("apply patches: %w", err)
	}
	cfg, err := patched.Config()
	if err != nil {
		return NodeConfig{}, err
	}
	warnings, err := cfg.Validate(metalMode{}, validation.WithLocal())
	warnings = slices.DeleteFunc(warnings, func(w string) bool { return slices.Contains(toleratedDeprecations, w) })
	if err != nil || len(warnings) > 0 {
		return NodeConfig{}, fmt.Errorf("validate for metal: %w", errors.Join(append([]error{err}, warningErrors(warnings)...)...))
	}
	encoded, err := cfg.EncodeBytes(encoder.WithComments(encoder.CommentsDisabled))
	if err != nil {
		return NodeConfig{}, err
	}

	return NodeConfig{Node: n, Config: cfg, Bytes: encoded}, nil
}

// toleratedDeprecations are the validation warnings machinery 1.14 raises for
// v1alpha1 fields whose replacement documents Talos 1.13 nodes cannot read.
// Every other warning fails the render.
var toleratedDeprecations = []string{
	".machine.files is deprecated; use dedicated configuration documents instead",
	".machine.baseRuntimeSpecOverrides is deprecated; use a CRIBaseRuntimeSpecConfig document instead",
}

// legacyInstallDefaults is the .machine.install machinery generates for the
// 1.12 and 1.13 contracts. From 1.14 machinery generates no .machine.install;
// minos keeps it so the state's install patches and the install behaviour stay
// the same across the Talos 1.13 to 1.14 upgrade.
func legacyInstallDefaults() *v1alpha1.InstallConfig {
	return &v1alpha1.InstallConfig{
		InstallWipe:              new(false),
		InstallGrubUseUKICmdline: new(true),
	}
}

func warningErrors(warnings []string) []error {
	errs := make([]error, 0, len(warnings))
	for _, w := range warnings {
		errs = append(errs, errors.New("warning: "+w))
	}

	return errs
}

// supportedContracts lists the Talos contracts minos renders, oldest first.
var supportedContracts = []*coreconfig.VersionContract{
	coreconfig.TalosVersion1_11,
	coreconfig.TalosVersion1_12,
	coreconfig.TalosVersion1_13,
	coreconfig.TalosVersion1_14,
}

// Contract returns the config contract of the declared Talos version and
// refuses versions outside the supported contracts.
func Contract(talosVersion string) (*coreconfig.VersionContract, error) {
	contract, err := coreconfig.ParseContractFromVersion(talosVersion)
	if err != nil {
		return nil, fmt.Errorf("talosVersion %q: %w", talosVersion, err)
	}
	for _, c := range supportedContracts {
		if *c == *contract {
			return c, nil
		}
	}

	return nil, fmt.Errorf("talosVersion %s is not supported: minos renders contracts %s to %s",
		talosVersion, supportedContracts[0], supportedContracts[len(supportedContracts)-1])
}

func selectNodes(nodes []state.Node, limit []string) ([]state.Node, error) {
	if len(limit) == 0 {
		return nodes, nil
	}
	var out []state.Node
	for _, n := range nodes {
		if slices.Contains(limit, n.Hostname) {
			out = append(out, n)
		}
	}
	for _, h := range limit {
		if !slices.ContainsFunc(nodes, func(n state.Node) bool { return n.Hostname == h }) {
			return nil, fmt.Errorf("unknown node %q", h)
		}
	}

	return out, nil
}

// checkNodePatchDirs refuses node patch directories without a declared node,
// so that a typo in a hostname never silently drops a node's patches.
func checkNodePatchDirs(c *state.Cluster) error {
	entries, err := os.ReadDir(filepath.Join(c.Dir, state.PatchesDir, "nodes"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.ContainsFunc(c.Nodes, func(n state.Node) bool { return n.Hostname == e.Name() }) {
			return fmt.Errorf("%s: no node %q declared in %s", filepath.Join(state.PatchesDir, "nodes", e.Name()), e.Name(), state.IdentityFile)
		}
	}

	return nil
}

// loadLayer loads the patches in rel (relative to the cluster dir), sorted by
// file name. A missing directory is an empty layer.
func loadLayer(c *state.Cluster, rel string) ([]configpatcher.Patch, error) {
	entries, err := os.ReadDir(filepath.Join(c.Dir, rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var patches []configpatcher.Patch
	for _, e := range entries {
		p, err := loadPatch(c, filepath.Join(rel, e.Name()))
		if err != nil {
			return nil, err
		}
		patches = append(patches, p)
	}

	return patches, nil
}

func loadPatch(c *state.Cluster, rel string) (configpatcher.Patch, error) {
	raw, err := os.ReadFile(filepath.Join(c.Dir, rel))
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasSuffix(rel, ".yaml.tpl"):
		if raw, err = execTemplate(rel, raw, c.TemplateData); err != nil {
			return nil, err
		}
	case strings.HasSuffix(rel, ".yaml"):
	default:
		return nil, fmt.Errorf("%s: patches must end in .yaml or .yaml.tpl", rel)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, fmt.Errorf("%s: empty patch", rel)
	}
	p, err := configpatcher.LoadPatch(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	if _, ok := p.(configpatcher.StrategicMergePatch); !ok {
		return nil, fmt.Errorf("%s: only strategic merge patches are supported", rel)
	}

	return p, nil
}

func execTemplate(name string, src []byte, data map[string]any) ([]byte, error) {
	tpl, err := template.New(name).Option("missingkey=error").Parse(string(src))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}
