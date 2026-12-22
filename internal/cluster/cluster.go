// Package cluster is the port through which minos reads and changes a live
// cluster: the Talos API of each node and the cluster's Kubernetes API.
//
// Reader is the read side. Plan uses only Reader, so a plan cannot change a
// cluster by construction. Port embeds Reader and adds the changes the
// rollout makes.
//
// Talos-side methods address a node by its declared address, Kubernetes-side
// methods by its node name (the declared hostname).
package cluster

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/deepworx/minos/internal/state"
)

// Reader is the read side of the cluster port.
type Reader interface {
	// DryRunApply asks the node which apply mode the config needs and what
	// it would change, without changing anything.
	DryRunApply(ctx context.Context, node state.Node, config []byte) (ApplyResult, error)
	// RunningInstaller reports the Talos version and Image Factory schematic
	// the node runs.
	RunningInstaller(ctx context.Context, node state.Node) (Installer, error)
	// BootID is the node's current kernel boot ID. It changes on every boot.
	BootID(ctx context.Context, node state.Node) (string, error)
	// EtcdHealth reports the etcd members as seen from the control planes.
	EtcdHealth(ctx context.Context, controlPlanes []state.Node) (EtcdHealth, error)
	// NodeReady reports whether the Kubernetes node's Ready condition is True.
	NodeReady(ctx context.Context, nodeName string) (bool, error)
	// NodeCordoned reports whether the Kubernetes node is unschedulable.
	NodeCordoned(ctx context.Context, nodeName string) (bool, error)
	// Pods lists the pods on nodeName, or in the whole cluster if nodeName
	// is empty.
	Pods(ctx context.Context, nodeName string) ([]Pod, error)
	// APIServerReady reports whether the kube-apiserver static pod on the
	// control plane node is Ready, as the node itself reports it.
	APIServerReady(ctx context.Context, node state.Node) (bool, error)
	// StaticPods reports, for each control-plane static pod on the node,
	// the definition Talos renders and the one the node's kubelet runs.
	StaticPods(ctx context.Context, node state.Node) ([]StaticPod, error)
	// PDBsCovering names the PodDisruptionBudgets in the pod's namespace
	// whose selector matches the pod's labels, sorted.
	PDBsCovering(ctx context.Context, pod Pod) ([]string, error)
	// KubernetesVersions reports the Kubernetes versions the node's active
	// machine config sets.
	KubernetesVersions(ctx context.Context, node state.Node) (KubernetesVersions, error)
}

// Port is the full cluster port: the read side plus the changes a rollout
// makes.
type Port interface {
	Reader
	// Apply applies the config in the given mode. ModeUnknown is an error,
	// never a default. A reboot-mode apply does not drain the node; the
	// caller drains first.
	Apply(ctx context.Context, node state.Node, config []byte, mode ApplyMode) (ApplyResult, error)
	// Cordon marks the Kubernetes node unschedulable.
	Cordon(ctx context.Context, nodeName string) error
	// Uncordon marks the Kubernetes node schedulable.
	Uncordon(ctx context.Context, nodeName string) error
	// Evict asks the eviction API, once, to evict the pod.
	Evict(ctx context.Context, pod Pod) (Eviction, error)
	// InstallUpgrade pulls the installer image and installs it to the
	// node's disk. It neither drains nor reboots; the new version boots
	// with the next reboot.
	InstallUpgrade(ctx context.Context, node state.Node, image string) error
	// Reboot reboots the node. It does not drain it.
	Reboot(ctx context.Context, node state.Node) error
	// UpgradeKubernetes upgrades the whole cluster from its lowest running
	// Kubernetes version to u.To: control-plane static pods node by node,
	// then the kubelets, then the manifests Talos manages.
	UpgradeKubernetes(ctx context.Context, u KubernetesUpgrade) error
}

// KubernetesUpgrade is a Kubernetes upgrade of the whole cluster.
type KubernetesUpgrade struct {
	// To is the target version, such as v1.36.8.
	To string
	// DryRun shows the planned component and manifest changes and changes
	// nothing.
	DryRun bool
	// Log receives the upgrade's progress lines.
	Log io.Writer
}

// KubernetesVersions are the Kubernetes versions, by component, that a
// machine config sets through its image tags: the kubelet on every node,
// and kube-apiserver, kube-controller-manager and kube-scheduler on
// control planes.
type KubernetesVersions map[string]string

// EvictionOutcome is how the eviction API answered.
type EvictionOutcome int

// Eviction outcomes.
const (
	EvictionUnknown EvictionOutcome = iota
	// Evicted means the eviction was accepted and the pod terminates.
	Evicted
	// EvictionGone means the pod no longer existed.
	EvictionGone
	// EvictionBlocked means a PodDisruptionBudget refused it (HTTP 429).
	// Retrying may succeed once the budget allows a disruption.
	EvictionBlocked
	// EvictionMultiplePDBs means the pod is covered by more than one
	// PodDisruptionBudget, which the eviction API never supports (HTTP 500).
	// Retrying cannot succeed.
	EvictionMultiplePDBs
)

// Eviction is the eviction API's answer for one pod.
type Eviction struct {
	Outcome EvictionOutcome
	// PDB names the blocking PodDisruptionBudget, if the API's cause named
	// it.
	PDB string
	// Message is the API's reason for a refused eviction.
	Message string
}

// ApplyMode is how a config change takes effect on a node. The zero value is
// not a mode, so that a mode is always chosen explicitly. (Talos' own zero
// value is REBOOT.)
type ApplyMode int

// Apply modes.
const (
	ModeUnknown ApplyMode = iota
	ModeNoReboot
	ModeReboot
	ModeStaged
)

var applyModes = [...]struct{ name, needs string }{
	ModeUnknown:  {"unknown", "an unknown mode"},
	ModeNoReboot: {"no reboot", "no reboot"},
	ModeReboot:   {"reboot", "a reboot"},
	ModeStaged:   {"staged", "staging until the next reboot"},
}

func (m ApplyMode) info() struct{ name, needs string } {
	if m < 0 || int(m) >= len(applyModes) {
		return applyModes[ModeUnknown]
	}

	return applyModes[m]
}

func (m ApplyMode) String() string { return m.info().name }

// Needs phrases the mode as what an apply needs, as in "apply needs a
// reboot".
func (m ApplyMode) Needs() string { return m.info().needs }

// ApplyResult is a node's answer to an apply or its dry run.
type ApplyResult struct {
	// Mode is the mode the node resolved the apply to.
	Mode ApplyMode
	// Changed is false when the config equals the node's running config.
	Changed bool
	// Diff is the node's unified diff of running against new config. It may
	// show secrets in clear text when secrets change.
	Diff string
}

// Installer identifies an installer image the way Talos records it: by
// version and schematic ID. The registry path is not recorded on the node.
type Installer struct {
	Version     string
	SchematicID string
}

// Matches reports whether i and target are the same installer. A leading
// "v" of the version does not matter.
func (i Installer) Matches(target Installer) bool {
	return versionKey(i.Version) == versionKey(target.Version) && i.SchematicID == target.SchematicID
}

func versionKey(v string) string { return strings.TrimPrefix(v, "v") }

// EtcdHealth is the etcd membership seen from the control planes.
type EtcdHealth struct {
	Members []EtcdMember
}

// EtcdMember is one etcd member's status.
type EtcdMember struct {
	Hostname string
	Learner  bool
	// LeaderID is the member's view of the leader. 0 means no leader.
	LeaderID uint64
	// Errors are the member's alarms and status errors.
	Errors []string
	// Err is set when the member's control plane did not answer.
	Err error
}

// Pod is a pod with what the rollout needs to judge it.
type Pod struct {
	Namespace string
	Name      string
	NodeName  string
	Phase     string
	Ready     bool
	// Terminating means the pod is being deleted (deletionTimestamp set).
	Terminating bool
	Owners      []Owner
	Labels      map[string]string
}

// StaticPod is one control-plane static pod (kube-apiserver,
// kube-controller-manager or kube-scheduler) on one node. Talos renders its
// definition; the kubelet picks a new one up only on its next poll.
type StaticPod struct {
	// Name is the component, such as kube-apiserver.
	Name string
	// Rendered identifies the definition Talos renders now, Running the
	// one of the pod the kubelet runs. "" means there is none.
	Rendered string
	Running  string
	// Ready is the Ready condition of the pod the kubelet runs.
	Ready bool
}

// Current reports whether the kubelet runs the definition Talos renders.
func (p StaticPod) Current() bool { return p.Rendered != "" && p.Running == p.Rendered }

// Pod phases, as Kubernetes names them.
const (
	PodSucceeded = "Succeeded"
	PodFailed    = "Failed"
)

// Owner kinds, as Kubernetes names them. A static pod is owned by its Node.
const (
	OwnerJob       = "Job"
	OwnerDaemonSet = "DaemonSet"
	OwnerNode      = "Node"
)

// Key is the pod's namespace/name.
func (p Pod) Key() string { return p.Namespace + "/" + p.Name }

// OwnedBy reports whether one of the pod's owners is of the given kind.
func (p Pod) OwnedBy(kind string) bool {
	for _, o := range p.Owners {
		if o.Kind == kind {
			return true
		}
	}

	return false
}

// Owner is a pod's controller or other owner reference.
type Owner struct {
	Kind string
	Name string
}

// Transient marks err as a failure to reach the API rather than an answer
// from it, such as a reset connection or an API that is briefly
// unavailable. The same call may succeed when retried. Transient(nil) is
// nil.
func Transient(err error) error {
	if err == nil {
		return nil
	}

	return &transientError{err}
}

// IsTransient reports whether err, or an error it wraps, was marked by
// Transient.
func IsTransient(err error) bool {
	var t *transientError

	return errors.As(err, &t)
}

type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }
