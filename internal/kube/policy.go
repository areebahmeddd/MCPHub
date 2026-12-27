package kube

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/evidence"
)

var (
	ErrNoPolicy  = errors.New("no BoxPolicy selects this pod")
	ErrAmbiguous = errors.New("more than one BoxPolicy selects this pod")
	ErrFinished  = errors.New("the pod is not running")
)

func Finished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

func Condition(pod *corev1.Pod) *corev1.PodCondition {
	i := slices.IndexFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == v1alpha1.ConditionContained })
	if i < 0 {
		return nil
	}
	return &pod.Status.Conditions[i]
}

func PolicyFor(ctx context.Context, c client.Reader, pod *corev1.Pod) (*v1alpha1.BoxPolicy, error) {
	var policies v1alpha1.BoxPolicyList
	if err := c.List(ctx, &policies, client.InNamespace(pod.Namespace)); err != nil {
		return nil, err
	}

	// The cache lists in random order, and the message about two policies should not change.
	slices.SortFunc(policies.Items, func(a, b v1alpha1.BoxPolicy) int { return strings.Compare(a.Name, b.Name) })

	var found *v1alpha1.BoxPolicy
	for i := range policies.Items {
		p := &policies.Items[i]
		selected, err := Selects(&p.Spec.PodSelector, pod)
		switch {
		case err != nil:
			// Its status says that it selects nothing. It must not take the pods of other
			// policies down with it.
		case !selected:
		case found != nil:
			return nil, fmt.Errorf("%w: %s and %s", ErrAmbiguous, found.Name, p.Name)
		default:
			found = p
		}
	}

	if found == nil {
		return nil, ErrNoPolicy
	}

	return found, nil
}

func CurrentRevision(ctx context.Context, c client.Reader, pod *corev1.Pod, policy *v1alpha1.BoxPolicy) (string, error) {
	var policies networkingv1.NetworkPolicyList
	if err := c.List(ctx, &policies, client.InNamespace(pod.Namespace)); err != nil {
		return "", err
	}
	return Revision(pod, policy, policies.Items)
}

// Evidence returns the signed record about pod if it still applies. The readable fields of the
// BoxReport are not used, since others may edit them.
func Evidence(ctx context.Context, c client.Reader, v evidence.Verifier, pod *corev1.Pod, revision string) (*evidence.Record, error) {
	var report v1alpha1.BoxReport
	if err := c.Get(ctx, client.ObjectKeyFromObject(pod), &report); apierrors.IsNotFound(err) {
		return nil, errors.New("waiting for a test")
	} else if err != nil {
		return nil, fmt.Errorf("no evidence: %w", err)
	}
	record, err := v.Verify(ctx, report.Evidence)
	if err != nil {
		return nil, fmt.Errorf("evidence is not genuine: %w", err)
	}
	switch {
	case record.Pod.UID != pod.UID:
		return nil, errors.New("evidence is about an earlier pod")
	case record.Report.Revision != revision:
		return nil, errors.New("the box has changed since it was tested")
	case !time.Now().Before(record.ExpiresAt.Time):
		return nil, errors.New("evidence has expired")
	}
	return record, nil
}
