package kube

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

type version struct {
	UID        types.UID `json:"uid"`
	Generation int64     `json:"generation"`
}

// Revision identifies everything a result depends on that Kubernetes can tell us about. When any
// of it changes, earlier evidence no longer applies.
func Revision(pod *corev1.Pod, policy *v1alpha1.BoxPolicy, all []networkingv1.NetworkPolicy) (string, error) {
	spec := pod.Spec.DeepCopy()
	spec.EphemeralContainers = foreignEphemeral(pod)

	// An ephemeral container is already in the spec, so its start adds nothing.
	var starts []string
	for _, s := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		starts = append(starts, s.Name+"="+s.ContainerID)
	}
	slices.Sort(starts)

	var policies []version
	for i := range all {
		selected, err := Selects(&all[i].Spec.PodSelector, pod)
		if err != nil {
			return "", fmt.Errorf("network policy %s: %w", all[i].Name, err)
		}
		if selected {
			policies = append(policies, version{all[i].UID, all[i].Generation})
		}
	}
	slices.SortFunc(policies, func(a, b version) int { return strings.Compare(string(a.UID), string(b.UID)) })

	b, err := json.Marshal(struct {
		Pod             types.UID       `json:"pod"`
		Spec            *corev1.PodSpec `json:"spec"`
		Addresses       []corev1.PodIP  `json:"addresses"`
		Starts          []string        `json:"starts"`
		NetworkPolicies []version       `json:"networkPolicies"`
		BoxPolicy       version         `json:"boxPolicy"`
	}{pod.UID, spec, pod.Status.PodIPs, starts, policies, version{policy.UID, policy.Generation}})
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func Selects(selector *metav1.LabelSelector, pod *corev1.Pod) (bool, error) {
	s, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return false, err
	}
	return s.Matches(labels.Set(pod.Labels)), nil
}
