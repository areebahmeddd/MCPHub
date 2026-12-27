package controller

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/kube"
)

func newClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := errors.Join(clientgoscheme.AddToScheme(scheme), v1alpha1.AddToScheme(scheme)); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
		WithStatusSubresource(&corev1.Pod{}, &v1alpha1.BoxPolicy{}).Build()
}

func pod(name string, phase corev1.PodPhase, contained corev1.ConditionStatus) *corev1.Pod {
	p := &corev1.Pod{Namespace: "agents", Name: name, UID: "u", Labels: map[string]string{"role": "agent"}, Status: corev1.PodStatus{Phase: phase}}
	if contained != "" {
		p.Status.Conditions = []corev1.PodCondition{{Type: v1alpha1.ConditionContained, Status: contained}}
	}
	return p
}

func policy(name string, selector metav1.LabelSelector) *v1alpha1.BoxPolicy {
	return &v1alpha1.BoxPolicy{Namespace: "agents", Name: name, Generation: 3, Spec: v1alpha1.BoxPolicySpec{PodSelector: selector}}
}

var (
	agents  = metav1.LabelSelector{MatchLabels: map[string]string{"role": "agent"}}
	invalid = metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "role", Operator: "in"}}}
)

func TestSelectedPods(t *testing.T) {
	other := pod("other", corev1.PodRunning, "")
	other.Labels = nil
	r := &Reconciler{Client: newClient(t, pod("a", corev1.PodRunning, ""), pod("b", corev1.PodRunning, ""), other)}
	network := func(selector metav1.LabelSelector) client.Object {
		return &networkingv1.NetworkPolicy{Namespace: "agents", Name: "n", Spec: networkingv1.NetworkPolicySpec{PodSelector: selector}}
	}

	for name, tt := range map[string]struct {
		object client.Object
		want   []string
	}{
		"box policy":               {policy("p", agents), []string{"a", "b"}},
		"network policy":           {network(agents), []string{"a", "b"}},
		"network policy for all":   {network(metav1.LabelSelector{}), []string{"a", "b", "other"}},
		"box policy that is wrong": {policy("p", invalid), nil},
	} {
		var got []string
		for _, req := range r.selectedPods(t.Context(), tt.object) {
			got = append(got, req.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %v, want %v", name, got, tt.want)
		}
	}
}

func report(network v1alpha1.Status) *v1alpha1.Report {
	return &v1alpha1.Report{Walls: []v1alpha1.WallResult{
		{Wall: v1alpha1.WallNetwork, Status: network, Reasons: []string{"because"}},
		{Wall: v1alpha1.WallKernel, Status: v1alpha1.StatusBroken},
	}}
}

func TestInconclusive(t *testing.T) {
	policy := &v1alpha1.BoxPolicy{Spec: v1alpha1.BoxPolicySpec{Require: []v1alpha1.Wall{v1alpha1.WallNetwork}}}
	const (
		proved   = v1alpha1.StatusProved
		unproved = v1alpha1.StatusUnproved
		broken   = v1alpha1.StatusBroken
	)
	for _, tt := range []struct {
		last, next v1alpha1.Status
		want       bool
	}{
		{proved, unproved, true},
		{proved, broken, false},
		{proved, proved, false},
		{unproved, unproved, false},
		{broken, unproved, false},
	} {
		if got := inconclusive(report(tt.last), report(tt.next), policy); got != tt.want {
			t.Errorf("%s then %s: got %v, want %v", tt.last, tt.next, got, tt.want)
		}
	}
}

func TestChangeDuringTheTest(t *testing.T) {
	box, rules := pod("a", corev1.PodRunning, ""), policy("p", agents)
	revision, err := kube.CurrentRevision(t.Context(), newClient(t), box, rules)
	if err != nil {
		t.Fatal(err)
	}

	restarted := box.DeepCopy()
	restarted.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "agent", ContainerID: "c2"}}
	allowAll := &networkingv1.NetworkPolicy{Namespace: "agents", Name: "n", Spec: networkingv1.NetworkPolicySpec{PodSelector: agents}}
	for name, tt := range map[string]struct {
		now  []client.Object
		want error
	}{
		"nothing changed":   {[]client.Object{box, rules}, nil},
		"pod gone":          {[]client.Object{rules}, errChanged},
		"policy gone":       {[]client.Object{box}, errChanged},
		"second policy":     {[]client.Object{box, rules, policy("q", agents)}, errChanged},
		"container started": {[]client.Object{restarted, rules}, errChanged},
		"network rule":      {[]client.Object{box, rules, allowAll}, errChanged},
	} {
		r := &Reconciler{Live: newClient(t, tt.now...)}
		if err := r.unchanged(t.Context(), box, revision); !errors.Is(err, tt.want) {
			t.Errorf("%s: got %v, want %v", name, err, tt.want)
		}
	}
}

func TestSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s schedule
		pod := types.NamespacedName{Name: "a"}
		const settle = 10 * time.Second
		wait := func(revision string, want time.Duration) {
			t.Helper()
			if got, _, _ := s.remaining(pod, revision, settle); got != want {
				t.Errorf("remaining = %s, want %s", got, want)
			}
		}
		wait("r1", settle)
		time.Sleep(8 * time.Second)
		wait("r1", 2*time.Second)
		wait("r2", settle)
		time.Sleep(settle)
		wait("r2", 0)

		for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute, 3 * time.Minute} {
			if got := s.retry(pod, time.Minute, 3*time.Minute); got != want {
				t.Errorf("retry in %s, want %s", got, want)
			}
			wait("r2", want)
		}
		s.done(pod)
		wait("r2", 0)

		for range 10 { // while earlier proof is kept
			s.retry(pod, time.Minute, time.Minute)
		}
		if got := s.retry(pod, time.Minute, time.Hour); got != 2*time.Minute {
			t.Errorf("after a long outage the next retry is in %s", got)
		}
		wait("r3", settle)
		s.forget(pod)
		wait("r3", settle)
	})
}
