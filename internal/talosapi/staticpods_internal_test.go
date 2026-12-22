package talosapi

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"

	"github.com/deepworx/minos/internal/cluster"
)

// renderedAPIServer is the pod of a k8s/StaticPod/kube-apiserver resource
// as Talos 1.14 renders it (trimmed to its metadata).
func renderedAPIServer(t *testing.T, configVersion string) map[string]any {
	t.Helper()
	raw, err := k8sruntime.DefaultUnstructuredConverter.ToUnstructured(&corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kube-apiserver",
			Namespace: "kube-system",
			Annotations: map[string]string{
				"talos.dev/secrets-version":     "2",
				"talos.dev/config-file-version": "3",
				"talos.dev/config-version":      configVersion,
			},
			Labels: map[string]string{"k8s-app": "kube-apiserver", "tier": "control-plane"},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "kube-apiserver", Image: "registry.k8s.io/kube-apiserver:v1.36.2"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return raw
}

// mirrorAPIServer is the mirror pod kube-system/kube-apiserver-cp-1 the
// kubelet creates for the static pod it runs.
func mirrorAPIServer(configVersion string, ready corev1.ConditionStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kube-apiserver-cp-1",
			Namespace: "kube-system",
			Annotations: map[string]string{
				"kubernetes.io/config.hash":     "0b1c2d3e4f",
				"kubernetes.io/config.mirror":   "0b1c2d3e4f",
				"kubernetes.io/config.seen":     "2026-12-20T09:14:02.123456789Z",
				"kubernetes.io/config.source":   "http",
				"talos.dev/secrets-version":     "2",
				"talos.dev/config-file-version": "3",
				"talos.dev/config-version":      configVersion,
			},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "Node", Name: "cp-1"}},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}},
		},
	}
}

func TestStaticPodState(t *testing.T) {
	const v4 = "config-file-version=3 config-version=4 secrets-version=2"
	const v5 = "config-file-version=3 config-version=5 secrets-version=2"
	terminating := mirrorAPIServer("5", corev1.ConditionTrue)
	terminating.DeletionTimestamp = &metav1.Time{}
	tests := []struct {
		name     string
		rendered map[string]any
		mirror   *corev1.Pod
		want     cluster.StaticPod
	}{
		{
			name:     "kubelet still runs the old pod, Ready",
			rendered: renderedAPIServer(t, "5"),
			mirror:   mirrorAPIServer("4", corev1.ConditionTrue),
			want:     cluster.StaticPod{Name: "kube-apiserver", Rendered: v5, Running: v4, Ready: true},
		},
		{
			name:     "kubelet runs the new pod, not yet Ready",
			rendered: renderedAPIServer(t, "5"),
			mirror:   mirrorAPIServer("5", corev1.ConditionFalse),
			want:     cluster.StaticPod{Name: "kube-apiserver", Rendered: v5, Running: v5},
		},
		{
			name:     "kubelet runs the new pod, Ready",
			rendered: renderedAPIServer(t, "5"),
			mirror:   mirrorAPIServer("5", corev1.ConditionTrue),
			want:     cluster.StaticPod{Name: "kube-apiserver", Rendered: v5, Running: v5, Ready: true},
		},
		{
			name:     "no mirror pod yet",
			rendered: renderedAPIServer(t, "5"),
			want:     cluster.StaticPod{Name: "kube-apiserver", Rendered: v5},
		},
		{
			name:     "mirror pod being deleted",
			rendered: renderedAPIServer(t, "5"),
			mirror:   terminating,
			want:     cluster.StaticPod{Name: "kube-apiserver", Rendered: v5},
		},
		{
			name:   "Talos renders no pod",
			mirror: mirrorAPIServer("5", corev1.ConditionTrue),
			want:   cluster.StaticPod{Name: "kube-apiserver", Running: v5, Ready: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := staticPodState("kube-apiserver", tt.rendered, tt.mirror)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestStaticPodStateRejectsARenderedPodWithoutTalosAnnotations(t *testing.T) {
	rendered := renderedAPIServer(t, "5")
	delete(rendered, "metadata")

	if _, err := staticPodState("kube-apiserver", rendered, nil); err == nil {
		t.Error("want an error for a rendered pod Talos did not annotate")
	}
}
