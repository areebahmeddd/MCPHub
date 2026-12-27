package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/probe"
)

func TestRevision(t *testing.T) {
	policy := &v1alpha1.BoxPolicy{UID: "p", Generation: 1}
	rules := func(generation int64, labels map[string]string) []networkingv1.NetworkPolicy {
		return []networkingv1.NetworkPolicy{{
			UID: "n", Generation: generation,
			Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: labels}},
		}}
	}

	revision := func(pod *corev1.Pod, policy *v1alpha1.BoxPolicy, rules []networkingv1.NetworkPolicy) string {
		t.Helper()
		r, err := Revision(pod, policy, rules)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	base := revision(agentPod(nil), policy, rules(1, nil))
	probeContainer := corev1.EphemeralContainer{
		Name: "superbox-probe-1", Command: []string{probe.Path, "hold"}, SecurityContext: probeSecurity(),
	}

	same := map[string]string{
		"our own probe": revision(agentPod(func(p *corev1.Pod) {
			p.Spec.EphemeralContainers = []corev1.EphemeralContainer{probeContainer}
			p.Status.EphemeralContainerStatuses = []corev1.ContainerStatus{{Name: "superbox-probe-1", ContainerID: "x"}}
		}), policy, rules(1, nil)),
		"a pod condition": revision(agentPod(func(p *corev1.Pod) {
			p.Status.Conditions = []corev1.PodCondition{{Type: v1alpha1.ConditionContained}}
		}), policy, rules(1, nil)),
	}

	for name, got := range same {
		if got != base {
			t.Errorf("%s changed the revision", name)
		}
	}

	unrelated := append(rules(1, nil), networkingv1.NetworkPolicy{Spec: networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "db"}},
	}})
	if revision(agentPod(nil), policy, unrelated) != base {
		t.Error("a network policy for other pods changed the revision")
	}

	different := map[string]string{
		"a container restart":      revision(agentPod(func(p *corev1.Pod) { p.Status.ContainerStatuses[0].ContainerID = "c2" }), policy, rules(1, nil)),
		"a new image":              revision(agentPod(func(p *corev1.Pod) { p.Spec.Containers[0].Image = "agent:2" }), policy, rules(1, nil)),
		"another pod":              revision(agentPod(func(p *corev1.Pod) { p.UID = "2" }), policy, rules(1, nil)),
		"an edited network policy": revision(agentPod(nil), policy, rules(2, nil)),
		"a removed network policy": revision(agentPod(nil), policy, nil),
		"a retargeted policy":      revision(agentPod(nil), policy, rules(1, map[string]string{"role": "db"})),
		"an edited box policy":     revision(agentPod(nil), &v1alpha1.BoxPolicy{UID: "p", Generation: 2}, rules(1, nil)),
		"an impostor named as ours": revision(agentPod(func(p *corev1.Pod) {
			c := *probeContainer.DeepCopy()
			c.SecurityContext.Capabilities.Add = []corev1.Capability{"NET_ADMIN"}
			p.Spec.EphemeralContainers = []corev1.EphemeralContainer{c}
		}), policy, rules(1, nil)),
		"an impostor with a secret": revision(agentPod(func(p *corev1.Pod) {
			c := *probeContainer.DeepCopy()
			c.EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{Name: "db"}}}
			p.Spec.EphemeralContainers = []corev1.EphemeralContainer{c}
		}), policy, rules(1, nil)),
	}

	for name, got := range different {
		if got == base {
			t.Errorf("%s did not change the revision", name)
		}
	}
}
