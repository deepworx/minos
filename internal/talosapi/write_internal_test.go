package talosapi

import (
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/deepworx/minos/internal/cluster"
)

// The 429 as kube-apiserver 1.36 returns it when a PDB allows no disruption.
func pdb429() error {
	err := apierrors.NewTooManyRequests("Cannot evict pod as it would violate the pod's disruption budget.", 0)
	err.ErrStatus.Details.Causes = []metav1.StatusCause{{
		Type:    policyv1.DisruptionBudgetCause,
		Message: "The disruption budget coredns needs 1 healthy pods and has 1 currently",
	}}

	return err
}

func TestEvictionOutcome(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want cluster.Eviction
	}{
		{"accepted", nil, cluster.Eviction{Outcome: cluster.Evicted}},
		{"gone", apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "web-1"), cluster.Eviction{Outcome: cluster.EvictionGone}},
		{"blocked by a PDB", pdb429(), cluster.Eviction{
			Outcome: cluster.EvictionBlocked,
			PDB:     "coredns",
			Message: "The disruption budget coredns needs 1 healthy pods and has 1 currently",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := evictionOutcome(tt.err)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEvictionOutcomeOfAPodUnderTwoPDBs(t *testing.T) {
	msg := "This pod has more than one PodDisruptionBudget, which the eviction subresource does not support."
	got, err := evictionOutcome(apierrors.NewInternalError(errors.New(msg)))
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != cluster.EvictionMultiplePDBs || !strings.Contains(got.Message, msg) {
		t.Errorf("got %+v", got)
	}
}

func TestEvictionOutcomePassesOtherErrorsOn(t *testing.T) {
	if _, err := evictionOutcome(apierrors.NewInternalError(errors.New("etcd is down"))); err == nil {
		t.Error("want an error")
	}
}

func TestPodsCarryTheirLabels(t *testing.T) {
	a := &Adapter{kube: fake.NewClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "web", Name: "web-1", Labels: map[string]string{"app": "web"}},
	})}

	pods, err := a.Pods(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}

	if len(pods) != 1 || pods[0].Labels["app"] != "web" {
		t.Errorf("got %+v", pods)
	}
}

func TestPDBsCoveringMatchesSelectorsAgainstThePodLabels(t *testing.T) {
	budget := func(ns, name string, sel *metav1.LabelSelector) *policyv1.PodDisruptionBudget {
		return &policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: sel},
		}
	}
	app := func(v string) *metav1.LabelSelector {
		return &metav1.LabelSelector{MatchLabels: map[string]string{"app": v}}
	}
	a := &Adapter{kube: fake.NewClientset(
		budget("web", "web-pdb", app("web")),
		budget("web", "web-tier", &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: "tier", Operator: metav1.LabelSelectorOpIn, Values: []string{"front"}},
		}}),
		budget("web", "db-pdb", app("db")),
		budget("web", "nil-selector", nil),
		budget("web", "empty-selector", &metav1.LabelSelector{}),
		budget("other", "web-pdb-elsewhere", app("web")),
	)}
	pod := cluster.Pod{Namespace: "web", Name: "web-1", Labels: map[string]string{"app": "web", "tier": "front"}}

	got, err := a.PDBsCovering(t.Context(), pod)
	if err != nil {
		t.Fatal(err)
	}

	// An empty selector matches every pod in the namespace, a nil one none.
	if want := []string{"empty-selector", "web-pdb", "web-tier"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestPodStatusReady(t *testing.T) {
	raw := map[string]any{"phase": "Running", "conditions": []any{
		map[string]any{"type": "Initialized", "status": "True"},
		map[string]any{"type": "Ready", "status": "True"},
	}}
	if ready, err := podStatusReady(raw); err != nil || !ready {
		t.Errorf("ready = %v, %v", ready, err)
	}
	raw["conditions"] = []any{map[string]any{"type": "Ready", "status": "False"}}
	if ready, err := podStatusReady(raw); err != nil || ready {
		t.Errorf("ready = %v, %v", ready, err)
	}
}
