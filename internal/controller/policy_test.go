package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func TestPolicyStatus(t *testing.T) {
	c := newClient(t,
		policy("good", agents), policy("bad", invalid), policy("none", metav1.LabelSelector{MatchLabels: map[string]string{"role": "typo"}}),
		pod("a", corev1.PodRunning, corev1.ConditionTrue), pod("b", corev1.PodRunning, corev1.ConditionFalse),
		pod("c", corev1.PodRunning, ""), pod("d", corev1.PodSucceeded, corev1.ConditionTrue),
	)
	r := &PolicyReconciler{c}
	for name, want := range map[string]struct {
		pods, proved int32
		accepted     metav1.ConditionStatus
	}{
		"good": {3, 1, metav1.ConditionTrue}, "bad": {0, 0, metav1.ConditionFalse}, "none": {0, 0, metav1.ConditionTrue},
	} {
		key := client.ObjectKey{Namespace: "agents", Name: name}
		if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		var got v1alpha1.BoxPolicy
		if err := c.Get(t.Context(), key, &got); err != nil {
			t.Fatal(err)
		}
		if s := got.Status; s.Pods != want.pods || s.Proved != want.proved || s.ObservedGeneration != 3 ||
			!meta.IsStatusConditionPresentAndEqual(s.Conditions, v1alpha1.ConditionAccepted, want.accepted) {
			t.Errorf("%s: status = %+v", name, s)
		}
	}
}
