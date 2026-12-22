package talosapi

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/siderolabs/talos/pkg/machinery/client"
	"github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// controlPlaneStaticPods are the static pods Talos renders on a control
// plane, by StaticPod resource ID.
var controlPlaneStaticPods = []string{k8s.APIServerID, k8s.ControllerManagerID, k8s.SchedulerID}

// talosAnnotationPrefix marks the annotations Talos puts on each static pod
// it renders: talos.dev/config-version, talos.dev/secrets-version and, for
// kube-apiserver, talos.dev/config-file-version. They change whenever the
// pod's inputs change, and the kubelet copies them onto the mirror pod.
const talosAnnotationPrefix = "talos.dev/"

// StaticPods implements cluster.Reader. It compares the talos.dev/
// annotations of the pod in each k8s/StaticPod resource of the node, which
// is what Talos serves the kubelet, with those of the node's mirror pod
// (kube-system/<component>-<node name>). The kubelet recreates the mirror
// pod when it starts a new definition, so a match means it runs the pod
// Talos renders, and the mirror pod's Ready condition is that pod's.
//
// StaticPodStatus carries no such annotations, only the pod status, and
// the StaticPod resource version is never passed to the kubelet, so
// neither can tell an old pod from a new one.
func (a *Adapter) StaticPods(ctx context.Context, node state.Node) ([]cluster.StaticPod, error) {
	list, err := safe.StateListAll[*k8s.StaticPod](client.WithNode(ctx, node.Address), a.talos.COSI)
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("static pods: %w", err))
	}
	rendered := map[string]map[string]any{}
	for p := range list.All() {
		rendered[p.Metadata().ID()] = p.TypedSpec().Pod
	}
	kc, err := a.kubernetes(ctx)
	if err != nil {
		return nil, err
	}
	pods := make([]cluster.StaticPod, 0, len(controlPlaneStaticPods))
	for _, name := range controlPlaneStaticPods {
		mirror, err := kc.CoreV1().Pods("kube-system").Get(ctx, name+"-"+node.Hostname, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			mirror = nil
		case err != nil:
			return nil, transient(ctx, fmt.Errorf("mirror pod of %s: %w", name, err))
		}
		p, err := staticPodState(name, rendered[name], mirror)
		if err != nil {
			return nil, err
		}
		pods = append(pods, p)
	}

	return pods, nil
}

// staticPodState compares the pod Talos renders for the component (nil if
// none) with the kubelet's mirror pod of it (nil if none).
func staticPodState(name string, rendered map[string]any, mirror *corev1.Pod) (cluster.StaticPod, error) {
	p := cluster.StaticPod{Name: name}
	if rendered != nil {
		var pod corev1.Pod
		if err := k8sruntime.DefaultUnstructuredConverter.FromUnstructured(rendered, &pod); err != nil {
			return p, fmt.Errorf("static pod %s: %w", name, err)
		}
		p.Rendered = definition(pod.Annotations)
		if p.Rendered == "" {
			return p, fmt.Errorf("static pod %s: Talos rendered it without %s annotations", name, talosAnnotationPrefix)
		}
	}
	if mirror == nil || mirror.DeletionTimestamp != nil {
		return p, nil
	}
	p.Running = definition(mirror.Annotations)
	for _, c := range mirror.Status.Conditions {
		if c.Type == corev1.PodReady {
			p.Ready = c.Status == corev1.ConditionTrue
		}
	}

	return p, nil
}

// definition identifies a static pod definition by its talos.dev/
// annotations, as "config-file-version=3 config-version=5
// secrets-version=2".
func definition(annotations map[string]string) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(annotations)) {
		if key, ok := strings.CutPrefix(k, talosAnnotationPrefix); ok {
			parts = append(parts, key+"="+annotations[k])
		}
	}

	return strings.Join(parts, " ")
}
