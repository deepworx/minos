// Package state loads a cluster's declared state from its directory.
//
// Layout of a cluster directory:
//
//	minos.yaml           node identity (hostname, address, role, machine UUID), installer
//	schematic.yaml       Image Factory schematic of the installer
//	data.yaml            template data (names, versions, network)
//	talsecret.sops.yaml  SOPS-encrypted Talos secrets bundle
//	patches/all/         patches for every node
//	patches/controlplane/
//	patches/worker/
//	patches/nodes/<hostname>/
package state

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"

	"github.com/siderolabs/image-factory/pkg/schematic"
	"go.yaml.in/yaml/v4"
)

// File names inside a cluster directory.
const (
	IdentityFile  = "minos.yaml"
	SchematicFile = "schematic.yaml"
	DataFile      = "data.yaml"
	SecretsFile   = "talsecret.sops.yaml"
	PatchesDir    = "patches"
)

// Role is a node's machine type.
type Role string

// Roles a node can have.
const (
	RoleControlPlane Role = "controlplane"
	RoleWorker       Role = "worker"
)

// Node is a node's identity.
type Node struct {
	Hostname    string `yaml:"hostname"`
	Address     string `yaml:"address"`
	Role        Role   `yaml:"role"`
	MachineUUID string `yaml:"machineUUID"`
}

// Installer describes the installer image built by the Image Factory.
type Installer struct {
	SecureBoot bool `yaml:"secureBoot"`
}

// Data holds the values of data.yaml the render itself needs. Templates see
// the whole file through Cluster.TemplateData.
type Data struct {
	ClusterName       string   `yaml:"clusterName"`
	TalosVersion      string   `yaml:"talosVersion"`
	KubernetesVersion string   `yaml:"kubernetesVersion"`
	ClusterEndpoint   string   `yaml:"clusterEndpoint"`
	ClusterDomain     string   `yaml:"clusterDomain"`
	PodSubnets        []string `yaml:"podSubnets"`
	ServiceSubnets    []string `yaml:"serviceSubnets"`
}

// Cluster is the declared state of one cluster.
type Cluster struct {
	Dir          string
	Nodes        []Node
	Installer    Installer
	Schematic    *schematic.Schematic
	Data         Data
	TemplateData map[string]any
}

type identityFile struct {
	Nodes     []Node    `yaml:"nodes"`
	Installer Installer `yaml:"installer"`
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Load reads and checks the declared state in dir.
func Load(dir string) (*Cluster, error) {
	c := &Cluster{Dir: dir}

	var id identityFile
	if err := decodeFile(filepath.Join(dir, IdentityFile), &id, true); err != nil {
		return nil, err
	}
	if err := checkNodes(id.Nodes); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, IdentityFile), err)
	}
	c.Nodes, c.Installer = id.Nodes, id.Installer

	raw, err := os.ReadFile(filepath.Join(dir, SchematicFile))
	if err != nil {
		return nil, err
	}
	if c.Schematic, err = schematic.Unmarshal(raw); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, SchematicFile), err)
	}

	dataPath := filepath.Join(dir, DataFile)
	if err := decodeFile(dataPath, &c.Data, false); err != nil {
		return nil, err
	}
	if err := decodeFile(dataPath, &c.TemplateData, false); err != nil {
		return nil, err
	}
	if err := checkData(c.Data); err != nil {
		return nil, fmt.Errorf("%s: %w", dataPath, err)
	}

	return c, nil
}

// SecretsPath is the path of the cluster's encrypted secrets bundle.
func (c *Cluster) SecretsPath() string {
	return filepath.Join(c.Dir, SecretsFile)
}

// ControlPlanes are the cluster's control plane nodes, in declaration order.
func (c *Cluster) ControlPlanes() []Node {
	var cps []Node
	for _, n := range c.Nodes {
		if n.Role == RoleControlPlane {
			cps = append(cps, n)
		}
	}

	return cps
}

func decodeFile(path string, out any, strict bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(strict)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	return nil
}

func checkNodes(nodes []Node) error {
	if len(nodes) == 0 {
		return errors.New("no nodes declared")
	}
	seen := map[string]bool{}
	uuidOwner := map[string]string{}
	for _, n := range nodes {
		switch {
		case n.Hostname == "":
			return errors.New("node without hostname")
		case seen[n.Hostname]:
			return fmt.Errorf("node %s declared twice", n.Hostname)
		case n.Role != RoleControlPlane && n.Role != RoleWorker:
			return fmt.Errorf("node %s: role %q is neither %s nor %s", n.Hostname, n.Role, RoleControlPlane, RoleWorker)
		case !uuidPattern.MatchString(n.MachineUUID):
			return fmt.Errorf("node %s: machineUUID %q is not a lower-case UUID", n.Hostname, n.MachineUUID)
		case uuidOwner[n.MachineUUID] != "":
			return fmt.Errorf("node %s: machineUUID %s also declared by %s", n.Hostname, n.MachineUUID, uuidOwner[n.MachineUUID])
		}
		if _, err := netip.ParseAddr(n.Address); err != nil {
			return fmt.Errorf("node %s: address: %w", n.Hostname, err)
		}
		seen[n.Hostname] = true
		uuidOwner[n.MachineUUID] = n.Hostname
	}

	return nil
}

func checkData(d Data) error {
	required := []struct{ key, value string }{
		{"clusterName", d.ClusterName},
		{"talosVersion", d.TalosVersion},
		{"kubernetesVersion", d.KubernetesVersion},
		{"clusterEndpoint", d.ClusterEndpoint},
		{"clusterDomain", d.ClusterDomain},
	}
	for _, r := range required {
		if r.value == "" {
			return fmt.Errorf("%s is required", r.key)
		}
	}
	if len(d.PodSubnets) == 0 || len(d.ServiceSubnets) == 0 {
		return errors.New("podSubnets and serviceSubnets are required")
	}

	return nil
}
