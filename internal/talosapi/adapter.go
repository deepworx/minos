package talosapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cosi-project/runtime/pkg/safe"
	machineapi "github.com/siderolabs/talos/pkg/machinery/api/machine"
	"github.com/siderolabs/talos/pkg/machinery/client"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/siderolabs/talos/pkg/machinery/resources/runtime"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// apiserverStaticPod is the ID prefix of the kube-apiserver static pod
// status on a control plane ("kube-system/kube-apiserver-<node name>").
const apiserverStaticPod = "kube-system/kube-apiserver-"

// RunCertTTL is the lifetime of the in-memory client cert of one minos run.
// It outlasts the rollout of a large cluster, so that reconnects late in a run
// still authenticate.
const RunCertTTL = 24 * time.Hour

// schematicExtension is the virtual extension through which an Image
// Factory image reports its schematic ID as the extension version.
const schematicExtension = "schematic"

// Adapter implements the cluster port on the Talos and Kubernetes APIs.
type Adapter struct {
	talos         *client.Client
	config        *clientconfig.Config
	controlPlanes []state.Node

	kubeMu sync.Mutex
	kube   kubernetes.Interface
}

var _ cluster.Reader = (*Adapter)(nil)

// Connect opens a Talos client to the cluster's control planes with
// credentials derived in memory from the bundle. Kubernetes access is
// fetched through the Talos API on first use, also in memory.
func Connect(ctx context.Context, c *state.Cluster, b *secrets.Bundle) (*Adapter, error) {
	cfg, err := ClientConfig(c, b, RunCertTTL)
	if err != nil {
		return nil, err
	}
	tc, err := client.New(ctx, client.WithConfig(cfg))
	if err != nil {
		return nil, fmt.Errorf("talos client: %w", err)
	}
	return &Adapter{talos: tc, config: cfg, controlPlanes: c.ControlPlanes()}, nil
}

// Close closes the Talos client.
func (a *Adapter) Close() error {
	return a.talos.Close()
}

// DryRunApply implements cluster.Reader with an AUTO-mode dry run, which
// changes nothing on the node.
func (a *Adapter) DryRunApply(ctx context.Context, node state.Node, config []byte) (cluster.ApplyResult, error) {
	resp, err := a.talos.ApplyConfiguration(client.WithNode(ctx, node.Address), &machineapi.ApplyConfigurationRequest{
		Data:   config,
		Mode:   machineapi.ApplyConfigurationRequest_AUTO,
		DryRun: true,
	})
	if err != nil {
		return cluster.ApplyResult{}, fmt.Errorf("apply dry run: %w", err)
	}
	if len(resp.GetMessages()) != 1 {
		return cluster.ApplyResult{}, fmt.Errorf("apply dry run: %d replies, want 1", len(resp.GetMessages()))
	}
	m := resp.GetMessages()[0]

	return parseApplyReply(m.GetMode(), m.GetModeDetails())
}

// parseApplyReply maps Talos' resolved apply mode and its dry-run summary
// ("Dry run summary:\n<mode> (skipped in dry-run).\nConfig diff:\n\n<diff
// or No changes.>") to an ApplyResult.
func parseApplyReply(mode machineapi.ApplyConfigurationRequest_Mode, details string) (cluster.ApplyResult, error) {
	var r cluster.ApplyResult
	switch mode {
	case machineapi.ApplyConfigurationRequest_NO_REBOOT:
		r.Mode = cluster.ModeNoReboot
	case machineapi.ApplyConfigurationRequest_REBOOT:
		r.Mode = cluster.ModeReboot
	case machineapi.ApplyConfigurationRequest_STAGED:
		r.Mode = cluster.ModeStaged
	default:
		return r, fmt.Errorf("unexpected apply mode %s", mode)
	}
	const marker = "Config diff:\n\n"
	_, diff, ok := strings.Cut(details, marker)
	if !ok {
		return r, fmt.Errorf("no config diff in apply reply %q", details)
	}
	if strings.TrimSpace(diff) != "No changes." {
		r.Changed = true
		r.Diff = diff
	}

	return r, nil
}

// RunningInstaller implements cluster.Reader from the node's Talos version
// and the schematic extension the Image Factory bakes into every image.
func (a *Adapter) RunningInstaller(ctx context.Context, node state.Node) (cluster.Installer, error) {
	nctx := client.WithNode(ctx, node.Address)
	v, err := a.talos.Version(nctx)
	if err != nil {
		return cluster.Installer{}, fmt.Errorf("version: %w", err)
	}
	if len(v.GetMessages()) != 1 {
		return cluster.Installer{}, fmt.Errorf("version: %d replies, want 1", len(v.GetMessages()))
	}
	inst := cluster.Installer{Version: v.GetMessages()[0].GetVersion().GetTag()}

	exts, err := safe.StateListAll[*runtime.ExtensionStatus](nctx, a.talos.COSI)
	if err != nil {
		return cluster.Installer{}, fmt.Errorf("extensions: %w", err)
	}
	for e := range exts.All() {
		if md := e.TypedSpec().Metadata; md.Name == schematicExtension {
			inst.SchematicID = md.Version
		}
	}
	if inst.SchematicID == "" {
		return cluster.Installer{}, errors.New("node reports no schematic extension; not an Image Factory image")
	}

	return inst, nil
}

// BootID implements cluster.Reader.
func (a *Adapter) BootID(ctx context.Context, node state.Node) (string, error) {
	r, err := a.talos.Read(client.WithNode(ctx, node.Address), "/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", transient(ctx, fmt.Errorf("boot ID: %w", err))
	}
	defer r.Close() //nolint:errcheck
	raw, err := io.ReadAll(r)
	if err != nil {
		return "", transient(ctx, fmt.Errorf("boot ID: %w", err))
	}

	return strings.TrimSpace(string(raw)), nil
}

// EtcdHealth implements cluster.Reader. It lists the members from the first
// control plane that answers and asks each control plane for its status.
func (a *Adapter) EtcdHealth(ctx context.Context, controlPlanes []state.Node) (cluster.EtcdHealth, error) {
	var listed []*machineapi.EtcdMember
	var listErr error
	for _, cp := range controlPlanes {
		ml, err := a.talos.EtcdMemberList(client.WithNode(ctx, cp.Address), &machineapi.EtcdMemberListRequest{})
		if err == nil && len(ml.GetMessages()) == 1 {
			listed = ml.GetMessages()[0].GetMembers()
			listErr = nil

			break
		}
		listErr = errors.Join(listErr, fmt.Errorf("%s: %w", cp.Hostname, err))
	}
	if listErr != nil {
		return cluster.EtcdHealth{}, fmt.Errorf("etcd member list: %w", listErr)
	}

	isMember := map[string]bool{}
	for _, l := range listed {
		isMember[l.GetHostname()] = true
	}
	var h cluster.EtcdHealth
	declared := map[string]bool{}
	for _, cp := range controlPlanes {
		declared[cp.Hostname] = true
		m := cluster.EtcdMember{Hostname: cp.Hostname}
		st, err := a.talos.EtcdStatus(client.WithNode(ctx, cp.Address))
		switch {
		case err != nil:
			m.Err = err
		case len(st.GetMessages()) != 1:
			m.Err = fmt.Errorf("etcd status: %d replies, want 1", len(st.GetMessages()))
		case !isMember[cp.Hostname]:
			m.Err = errors.New("control plane is not an etcd member")
		default:
			s := st.GetMessages()[0].GetMemberStatus()
			m.LeaderID, m.Learner, m.Errors = s.GetLeader(), s.GetIsLearner(), s.GetErrors()
		}
		h.Members = append(h.Members, m)
	}
	for _, l := range listed {
		if !declared[l.GetHostname()] {
			h.Members = append(h.Members, cluster.EtcdMember{
				Hostname: l.GetHostname(),
				Learner:  l.GetIsLearner(),
				Err:      errors.New("etcd member is not a declared control plane"),
			})
		}
	}

	return h, nil
}

// NodeReady implements cluster.Reader.
func (a *Adapter) NodeReady(ctx context.Context, nodeName string) (bool, error) {
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return false, err
	}
	n, err := kc.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return false, transient(ctx, err)
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue, nil
		}
	}

	return false, nil
}

// NodeCordoned implements cluster.Reader from spec.unschedulable.
func (a *Adapter) NodeCordoned(ctx context.Context, nodeName string) (bool, error) {
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return false, err
	}
	n, err := kc.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return false, transient(ctx, err)
	}

	return n.Spec.Unschedulable, nil
}

// Pods implements cluster.Reader.
func (a *Adapter) Pods(ctx context.Context, nodeName string) ([]cluster.Pod, error) {
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return nil, err
	}
	opts := metav1.ListOptions{}
	if nodeName != "" {
		opts.FieldSelector = "spec.nodeName=" + nodeName
	}
	list, err := kc.CoreV1().Pods("").List(ctx, opts)
	if err != nil {
		return nil, transient(ctx, err)
	}
	pods := make([]cluster.Pod, 0, len(list.Items))
	for _, p := range list.Items {
		pod := cluster.Pod{
			Namespace:   p.Namespace,
			Name:        p.Name,
			NodeName:    p.Spec.NodeName,
			Phase:       string(p.Status.Phase),
			Terminating: p.DeletionTimestamp != nil,
			Labels:      p.Labels,
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady {
				pod.Ready = c.Status == corev1.ConditionTrue
			}
		}
		for _, o := range p.OwnerReferences {
			pod.Owners = append(pod.Owners, cluster.Owner{Kind: o.Kind, Name: o.Name})
		}
		pods = append(pods, pod)
	}

	return pods, nil
}

// APIServerReady implements cluster.Reader from the kube-apiserver static
// pod status the node's kubelet reports to Talos. It does not depend on the
// cluster endpoint, which another control plane may answer.
func (a *Adapter) APIServerReady(ctx context.Context, node state.Node) (bool, error) {
	list, err := safe.StateListAll[*k8s.StaticPodStatus](client.WithNode(ctx, node.Address), a.talos.COSI)
	if err != nil {
		return false, transient(ctx, fmt.Errorf("static pod status: %w", err))
	}
	for s := range list.All() {
		if !strings.HasPrefix(s.Metadata().ID(), apiserverStaticPod) {
			continue
		}

		return podStatusReady(s.TypedSpec().PodStatus)
	}

	return false, nil
}

func podStatusReady(raw map[string]any) (bool, error) {
	var st corev1.PodStatus
	if err := k8sruntime.DefaultUnstructuredConverter.FromUnstructured(raw, &st); err != nil {
		return false, fmt.Errorf("static pod status: %w", err)
	}
	for _, c := range st.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue, nil
		}
	}

	return false, nil
}

// PDBsCovering implements cluster.Reader the way the eviction API picks a
// pod's budgets: a policy/v1 PDB in the pod's namespace whose selector
// matches the pod's labels. An empty selector matches every pod, a missing
// one none.
func (a *Adapter) PDBsCovering(ctx context.Context, pod cluster.Pod) ([]string, error) {
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return nil, err
	}
	list, err := kc.PolicyV1().PodDisruptionBudgets(pod.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, transient(ctx, err)
	}
	var names []string
	for _, pdb := range list.Items {
		sel, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
		if err != nil || !sel.Matches(labels.Set(pod.Labels)) {
			continue
		}
		names = append(names, pdb.Name)
	}
	slices.Sort(names)

	return names, nil
}

// kubernetes returns a Kubernetes client built from an admin kubeconfig that
// a control plane generates over the Talos API. It stays in memory. Only a
// working client is cached, so a control plane that is down is retried.
func (a *Adapter) kubernetes(ctx context.Context) (kubernetes.Interface, error) {
	a.kubeMu.Lock()
	defer a.kubeMu.Unlock()
	if a.kube != nil {
		return a.kube, nil
	}
	var errs error
	for _, cp := range a.controlPlanes {
		raw, err := a.talos.Kubeconfig(client.WithNode(ctx, cp.Address))
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("%s: %w", cp.Hostname, err))

			continue
		}
		rc, err := clientcmd.RESTConfigFromKubeConfig(raw)
		if err != nil {
			return nil, fmt.Errorf("kubeconfig from %s: %w", cp.Hostname, err)
		}
		kc, err := kubernetes.NewForConfig(rc)
		if err != nil {
			return nil, err
		}
		a.kube = kc

		return kc, nil
	}

	return nil, transient(ctx, fmt.Errorf("kubeconfig through the Talos API: %w", errs))
}
