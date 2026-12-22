// Package clustertest provides a scripted fake of the cluster port.
package clustertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// Call is one call the fake received.
type Call struct {
	Method string
	// Node is the hostname of the Talos node or the Kubernetes node name.
	Node   string
	Config []byte
	Mode   cluster.ApplyMode
	// Pod is the namespace/name of an evicted pod.
	Pod string
	// Image is the installer image of an InstallUpgrade.
	Image string
	// Version and DryRun are the target and the dry-run flag of an
	// UpgradeKubernetes.
	Version string
	DryRun  bool
}

// Fake answers from scripted per-node values (keyed by hostname) and records
// every call. A node without a scripted answer is an error.
//
// The write side simulates a cluster just enough for a rollout, and for a
// rerun of an interrupted one: a reboot-mode Apply gives the node a new boot
// ID, and a later dry run of the config an Apply made active reports no
// changes. InstallUpgrade installs an Image Factory image
// (<registry>/<flavor>/<schematic>:<version>) that the next Reboot makes the
// running installer, with a new boot ID. Cordon and Uncordon flip Cordoned,
// and an accepted eviction removes the pod from PodList. An UpgradeKubernetes
// that is not a dry run sets every component in KubeVersions to the target.
type Fake struct {
	DryRuns    map[string]cluster.ApplyResult
	Installers map[string]cluster.Installer
	BootIDs    map[string]string
	Ready      map[string]bool
	APIServer  map[string]bool
	// StaticPodList is the control-plane static pods of a node.
	StaticPodList map[string][]cluster.StaticPod
	PodList       []cluster.Pod
	Etcd          cluster.EtcdHealth
	Cordoned      map[string]bool
	// Blocks refuses the eviction of a pod (namespace/name) with a PDB 429.
	Blocks map[string]Block
	// PDBs names the PDBs whose selector matches a pod (namespace/name). A
	// pod covered by more than one is refused as the eviction API does.
	PDBs map[string][]string
	// KubeVersions are the Kubernetes versions of a node's active config.
	KubeVersions map[string]cluster.KubernetesVersions
	// Errs makes every call for a node fail with the given error.
	Errs map[string]error
	// InstallErrs makes InstallUpgrade on a node fail with the given error.
	InstallErrs map[string]error
	// OnCall, if set, runs after each call is recorded and before it is
	// answered. A scenario uses it to change the fake as the rollout goes.
	OnCall func(f *Fake, c Call)
	// Fail, if set, makes a call fail with the error it returns for it.
	Fail func(c Call) error
	// Hang, if set, makes a call it returns true for block until the call's
	// context is done, then fail with the context's error: a node or API
	// that never answers.
	Hang func(c Call) bool

	mu        sync.Mutex
	calls     []Call
	active    map[string][]byte
	installed map[string]cluster.Installer
}

var _ cluster.Port = (*Fake)(nil)

// Forever is a Block that never lets an eviction through.
const Forever = -1

// Block scripts the eviction API's 429 for one pod.
type Block struct {
	// Times is how many evictions are refused before one goes through, or
	// Forever.
	Times int
	// Cause is the PDB name the 429's cause message names.
	Cause string
}

// Calls returns the calls received so far, in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]Call(nil), f.calls...)
}

func (f *Fake) record(ctx context.Context, c Call) error {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	err := f.Errs[c.Node]
	f.mu.Unlock()
	if f.OnCall != nil {
		f.OnCall(f, c)
	}
	if f.Fail != nil {
		if ferr := f.Fail(c); ferr != nil {
			return ferr
		}
	}
	if f.Hang != nil && f.Hang(c) {
		<-ctx.Done()

		return ctx.Err()
	}

	return err
}

func lookup[T any](m map[string]T, method, node string) (T, error) {
	v, ok := m[node]
	if !ok {
		var zero T

		return zero, fmt.Errorf("fake: %s: no answer scripted for %s", method, node)
	}

	return v, nil
}

// DryRunApply implements cluster.Reader.
func (f *Fake) DryRunApply(ctx context.Context, node state.Node, config []byte) (cluster.ApplyResult, error) {
	if err := f.record(ctx, Call{Method: "DryRunApply", Node: node.Hostname, Config: config}); err != nil {
		return cluster.ApplyResult{}, err
	}
	r, err := lookup(f.DryRuns, "DryRunApply", node.Hostname)
	if err == nil && f.active[node.Hostname] != nil && bytes.Equal(f.active[node.Hostname], config) {
		return cluster.ApplyResult{Mode: r.Mode}, nil
	}

	return r, err
}

// RunningInstaller implements cluster.Reader.
func (f *Fake) RunningInstaller(ctx context.Context, node state.Node) (cluster.Installer, error) {
	if err := f.record(ctx, Call{Method: "RunningInstaller", Node: node.Hostname}); err != nil {
		return cluster.Installer{}, err
	}

	return lookup(f.Installers, "RunningInstaller", node.Hostname)
}

// BootID implements cluster.Reader.
func (f *Fake) BootID(ctx context.Context, node state.Node) (string, error) {
	if err := f.record(ctx, Call{Method: "BootID", Node: node.Hostname}); err != nil {
		return "", err
	}

	return lookup(f.BootIDs, "BootID", node.Hostname)
}

// EtcdHealth implements cluster.Reader.
func (f *Fake) EtcdHealth(ctx context.Context, _ []state.Node) (cluster.EtcdHealth, error) {
	if err := f.record(ctx, Call{Method: "EtcdHealth"}); err != nil {
		return cluster.EtcdHealth{}, err
	}

	return f.Etcd, nil
}

// NodeReady implements cluster.Reader.
func (f *Fake) NodeReady(ctx context.Context, nodeName string) (bool, error) {
	if err := f.record(ctx, Call{Method: "NodeReady", Node: nodeName}); err != nil {
		return false, err
	}

	return lookup(f.Ready, "NodeReady", nodeName)
}

// NodeCordoned implements cluster.Reader from Cordoned. A node not in
// Cordoned is schedulable.
func (f *Fake) NodeCordoned(ctx context.Context, nodeName string) (bool, error) {
	if err := f.record(ctx, Call{Method: "NodeCordoned", Node: nodeName}); err != nil {
		return false, err
	}

	return f.Cordoned[nodeName], nil
}

// APIServerReady implements cluster.Reader.
func (f *Fake) APIServerReady(ctx context.Context, node state.Node) (bool, error) {
	if err := f.record(ctx, Call{Method: "APIServerReady", Node: node.Hostname}); err != nil {
		return false, err
	}

	return lookup(f.APIServer, "APIServerReady", node.Hostname)
}

// StaticPods implements cluster.Reader from StaticPodList.
func (f *Fake) StaticPods(ctx context.Context, node state.Node) ([]cluster.StaticPod, error) {
	if err := f.record(ctx, Call{Method: "StaticPods", Node: node.Hostname}); err != nil {
		return nil, err
	}
	pods, err := lookup(f.StaticPodList, "StaticPods", node.Hostname)

	return slices.Clone(pods), err
}

// SetStaticPod replaces the static pod of the node that has p's name.
func (f *Fake) SetStaticPod(node string, p cluster.StaticPod) {
	for i := range f.StaticPodList[node] {
		if f.StaticPodList[node][i].Name == p.Name {
			f.StaticPodList[node][i] = p
		}
	}
}

// Pods implements cluster.Reader.
func (f *Fake) Pods(ctx context.Context, nodeName string) ([]cluster.Pod, error) {
	if err := f.record(ctx, Call{Method: "Pods", Node: nodeName}); err != nil {
		return nil, err
	}
	var out []cluster.Pod
	for _, p := range f.PodList {
		if nodeName == "" || p.NodeName == nodeName {
			out = append(out, p)
		}
	}

	return out, nil
}

// PDBsCovering implements cluster.Reader from PDBs.
func (f *Fake) PDBsCovering(ctx context.Context, pod cluster.Pod) ([]string, error) {
	if err := f.record(ctx, Call{Method: "PDBsCovering", Node: pod.NodeName, Pod: pod.Key()}); err != nil {
		return nil, err
	}

	return slices.Sorted(slices.Values(f.PDBs[pod.Key()])), nil
}

// Apply implements cluster.Port. A reboot-mode apply gives the node a new
// boot ID.
func (f *Fake) Apply(ctx context.Context, node state.Node, config []byte, mode cluster.ApplyMode) (cluster.ApplyResult, error) {
	if mode == cluster.ModeUnknown {
		return cluster.ApplyResult{}, errors.New("fake: apply with unknown mode")
	}
	if err := f.record(ctx, Call{Method: "Apply", Node: node.Hostname, Config: config, Mode: mode}); err != nil {
		return cluster.ApplyResult{}, err
	}
	if mode == cluster.ModeReboot {
		f.reboot(node.Hostname)
	}
	if mode != cluster.ModeStaged {
		if f.active == nil {
			f.active = map[string][]byte{}
		}
		f.active[node.Hostname] = config
	}

	return cluster.ApplyResult{Mode: mode, Changed: true}, nil
}

// InstallUpgrade implements cluster.Port. The image boots with the next
// Reboot.
func (f *Fake) InstallUpgrade(ctx context.Context, node state.Node, image string) error {
	if err := f.record(ctx, Call{Method: "InstallUpgrade", Node: node.Hostname, Image: image}); err != nil {
		return err
	}
	if err := f.InstallErrs[node.Hostname]; err != nil {
		return err
	}
	inst, err := factoryInstaller(image)
	if err != nil {
		return err
	}
	if f.installed == nil {
		f.installed = map[string]cluster.Installer{}
	}
	f.installed[node.Hostname] = inst

	return nil
}

// factoryInstaller reads the installer from an Image Factory image
// reference.
func factoryInstaller(image string) (cluster.Installer, error) {
	ref := image[strings.LastIndex(image, "/")+1:]
	schematic, version, ok := strings.Cut(ref, ":")
	if !ok || schematic == "" || version == "" {
		return cluster.Installer{}, fmt.Errorf("fake: %q is not an Image Factory installer image", image)
	}

	return cluster.Installer{Version: version, SchematicID: schematic}, nil
}

// Reboot implements cluster.Port. The node gets a new boot ID and runs the
// installer installed last.
func (f *Fake) Reboot(ctx context.Context, node state.Node) error {
	if err := f.record(ctx, Call{Method: "Reboot", Node: node.Hostname}); err != nil {
		return err
	}
	f.reboot(node.Hostname)

	return nil
}

func (f *Fake) reboot(hostname string) {
	if f.BootIDs == nil {
		f.BootIDs = map[string]string{}
	}
	f.BootIDs[hostname] += "+rebooted"
	if inst, ok := f.installed[hostname]; ok {
		if f.Installers == nil {
			f.Installers = map[string]cluster.Installer{}
		}
		f.Installers[hostname] = inst
		delete(f.installed, hostname)
	}
}

// Cordon implements cluster.Port.
func (f *Fake) Cordon(ctx context.Context, nodeName string) error {
	return f.setCordoned(ctx, "Cordon", nodeName, true)
}

// Uncordon implements cluster.Port.
func (f *Fake) Uncordon(ctx context.Context, nodeName string) error {
	return f.setCordoned(ctx, "Uncordon", nodeName, false)
}

func (f *Fake) setCordoned(ctx context.Context, method, nodeName string, cordoned bool) error {
	if err := f.record(ctx, Call{Method: method, Node: nodeName}); err != nil {
		return err
	}
	if f.Cordoned == nil {
		f.Cordoned = map[string]bool{}
	}
	f.Cordoned[nodeName] = cordoned

	return nil
}

// Evict implements cluster.Port. A pod listed in Blocks is refused as
// scripted; any other pod is removed from PodList.
func (f *Fake) Evict(ctx context.Context, pod cluster.Pod) (cluster.Eviction, error) {
	if err := f.record(ctx, Call{Method: "Evict", Node: pod.NodeName, Pod: pod.Key()}); err != nil {
		return cluster.Eviction{}, err
	}
	if len(f.PDBs[pod.Key()]) > 1 {
		return cluster.Eviction{
			Outcome: cluster.EvictionMultiplePDBs,
			Message: "This pod has more than one PodDisruptionBudget, which the eviction subresource does not support.",
		}, nil
	}
	if b, ok := f.Blocks[pod.Key()]; ok && b.Times != 0 {
		if b.Times > 0 {
			b.Times--
			f.Blocks[pod.Key()] = b
		}

		return cluster.Eviction{
			Outcome: cluster.EvictionBlocked,
			PDB:     b.Cause,
			Message: fmt.Sprintf("The disruption budget %s needs 1 healthy pods and has 1 currently", b.Cause),
		}, nil
	}
	i := slices.IndexFunc(f.PodList, func(p cluster.Pod) bool { return p.Key() == pod.Key() })
	if i < 0 {
		return cluster.Eviction{Outcome: cluster.EvictionGone}, nil
	}
	f.PodList = slices.Delete(f.PodList, i, i+1)

	return cluster.Eviction{Outcome: cluster.Evicted}, nil
}

// SetPodReady sets the readiness of the pod namespace/name.
func (f *Fake) SetPodReady(key string, ready bool) {
	for i := range f.PodList {
		if f.PodList[i].Key() == key {
			f.PodList[i].Ready = ready
		}
	}
}

// KubernetesVersions implements cluster.Reader from KubeVersions.
func (f *Fake) KubernetesVersions(ctx context.Context, node state.Node) (cluster.KubernetesVersions, error) {
	if err := f.record(ctx, Call{Method: "KubernetesVersions", Node: node.Hostname}); err != nil {
		return nil, err
	}
	v, err := lookup(f.KubeVersions, "KubernetesVersions", node.Hostname)

	return maps.Clone(v), err
}

// UpgradeKubernetes implements cluster.Port. Unless it is a dry run, every
// node's components in KubeVersions move to the target.
func (f *Fake) UpgradeKubernetes(ctx context.Context, u cluster.KubernetesUpgrade) error {
	if err := f.record(ctx, Call{Method: "UpgradeKubernetes", Version: u.To, DryRun: u.DryRun}); err != nil {
		return err
	}
	if u.DryRun {
		return nil
	}
	for _, versions := range f.KubeVersions {
		for component := range versions {
			versions[component] = u.To
		}
	}

	return nil
}
