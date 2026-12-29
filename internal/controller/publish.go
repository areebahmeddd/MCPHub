package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/evidence"
	"github.com/areebahmeddd/superbox/internal/kube"
)

func (r *Reconciler) publish(ctx context.Context, pod *corev1.Pod, policy *v1alpha1.BoxPolicy, report *v1alpha1.Report) error {
	err := r.store(ctx, pod, policy, report)
	if err != nil {
		if len(report.Unmet(policy.Spec.Require)) == 0 {
			return err
		}
		// The earlier report may still say proved, and tokens would go on.
		earlier := &v1alpha1.BoxReport{Namespace: pod.Namespace, Name: pod.Name}
		err = errors.Join(err, client.IgnoreNotFound(r.Delete(ctx, earlier)))
	}
	return errors.Join(err, r.announce(ctx, pod, policy, report))
}

func (r *Reconciler) store(ctx context.Context, pod *corev1.Pod, policy *v1alpha1.BoxPolicy, report *v1alpha1.Report) error {
	expires := metav1.NewTime(report.CheckedAt.Add(2 * policy.Spec.Interval.Duration))
	signed, err := r.evidence(ctx, pod, policy, report, expires)
	if err != nil {
		return fmt.Errorf("sign evidence: %w", err)
	}
	stored := &v1alpha1.BoxReport{Namespace: pod.Namespace, Name: pod.Name}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, stored, func() error {
		// A new pod may have taken over the name.
		stored.OwnerReferences = nil
		stored.Report = *report
		stored.ExpiresAt = expires
		stored.Evidence = signed
		// Blocking the pod's deletion would need the right to change pod finalizers.
		return controllerutil.SetControllerReference(pod, stored, r.Scheme(), controllerutil.WithBlockOwnerDeletion(false))
	}); err != nil {
		return fmt.Errorf("store report: %w", err)
	}
	return nil
}

func (r *Reconciler) evidence(ctx context.Context, pod *corev1.Pod, policy *v1alpha1.BoxPolicy, report *v1alpha1.Report, expires metav1.Time) (string, error) {
	return r.Keys.Ring().Current(time.Now()).Evidence.Sign(ctx, evidence.Record{
		Issuer: r.Issuer,
		Pod:    evidence.Pod{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID},
		Policy: evidence.Policy{
			Name:       policy.Name,
			Generation: policy.Generation,
			Mode:       policy.Spec.Mode,
			Require:    policy.Spec.Require,
			Allow:      policy.Spec.Allow,
		},
		ExpiresAt: expires,
		Report:    *report,
	})
}

func (r *Reconciler) announce(ctx context.Context, pod *corev1.Pod, policy *v1alpha1.BoxPolicy, report *v1alpha1.Report) error {
	unmet := report.Unmet(policy.Spec.Require)
	if len(unmet) == 0 {
		return r.setCondition(ctx, pod, corev1.ConditionTrue, "Proved", "every required wall is proved")
	}
	return r.setCondition(ctx, pod, corev1.ConditionFalse, "NotProved", explain(report, unmet))
}

func (r *Reconciler) breach(ctx context.Context, pod *corev1.Pod, policy *v1alpha1.BoxPolicy, report *v1alpha1.Report) error {
	if policy.Spec.Mode != v1alpha1.ModeEnforce || policy.Spec.OnBreach != v1alpha1.BreachDelete || !broken(report, policy) {
		return nil
	}
	if err := r.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}); err != nil {
		if apierrors.IsForbidden(err) {
			r.Events.Eventf(pod, nil, corev1.EventTypeWarning, "BreachNotDeleted", "Delete", "superboxd may not delete pods: set allowDelete in the Helm chart")
		}
		return client.IgnoreNotFound(err)
	}
	r.Events.Eventf(pod, nil, corev1.EventTypeWarning, "BreachDeleted", "Delete", "deleted the pod: %s",
		explain(report, report.Unmet(policy.Spec.Require)))
	return nil
}

func (r *Reconciler) withdraw(ctx context.Context, pod *corev1.Pod, reason error) error {
	report := &v1alpha1.BoxReport{Namespace: pod.Namespace, Name: pod.Name}
	err := r.Get(ctx, client.ObjectKeyFromObject(pod), report)
	if err == nil {
		err = r.Delete(ctx, report)
	}
	// A report that cannot be deleted must not leave the pod Contained.
	err = client.IgnoreNotFound(err)

	// A pod that never had anything to do with superbox is left alone.
	if errors.Is(reason, kube.ErrNoPolicy) && kube.Condition(pod) == nil && !gated(pod) {
		return err
	}

	code := "NoPolicy"
	switch {
	case errors.Is(reason, kube.ErrAmbiguous):
		code = "Ambiguous"
	case errors.Is(reason, kube.ErrFinished):
		if kube.Condition(pod) == nil {
			return err
		}
		code = "Finished"
	}

	return errors.Join(err, r.setCondition(ctx, pod, corev1.ConditionFalse, code, reason.Error()))
}

func (r *Reconciler) waiting(ctx context.Context, pod *corev1.Pod, stale, reason error) error {
	if stale == nil {
		return nil
	}
	return r.setCondition(ctx, pod, corev1.ConditionFalse, "Untested", shorten(reason.Error()))
}

func (r *Reconciler) setCondition(ctx context.Context, pod *corev1.Pod, status corev1.ConditionStatus, reason, message string) error {
	next := corev1.PodCondition{
		Type:               v1alpha1.ConditionContained,
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: metav1.Now(),
	}

	changed := pod.DeepCopy()
	last := kube.Condition(changed)
	switch {
	case last == nil:
		changed.Status.Conditions = append(changed.Status.Conditions, next)
	case last.Status == status && last.Reason == reason && last.Message == message:
		return nil
	default:
		if last.Status == status {
			next.LastTransitionTime = last.LastTransitionTime
		}
		*last = next
	}

	if err := r.Status().Patch(ctx, changed, client.StrategicMergeFrom(pod)); err != nil {
		return client.IgnoreNotFound(err)
	}

	*pod = *changed

	kind := corev1.EventTypeNormal
	if reason == "NotProved" || reason == "Ambiguous" {
		kind = corev1.EventTypeWarning
	}
	r.Events.Eventf(pod, nil, kind, reason, "Test", "%s", message)
	return nil
}

func gated(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Spec.ReadinessGates, func(g corev1.PodReadinessGate) bool {
		return g.ConditionType == v1alpha1.ConditionContained
	})
}

func explain(report *v1alpha1.Report, unmet []v1alpha1.Wall) string {
	parts := make([]string, 0, len(unmet))
	for _, w := range report.Walls {
		if slices.Contains(unmet, w.Wall) {
			parts = append(parts, fmt.Sprintf("%s is %s: %s", w.Wall, w.Status, strings.Join(w.Reasons, ", ")))
		}
	}
	return shorten(strings.Join(parts, "; "))
}

// Kubernetes refuses an event with a note of more than 1024 bytes.
func shorten(text string) string {
	const limit = 900
	if len(text) > limit {
		text = strings.ToValidUTF8(text[:limit], "") + "…"
	}
	return text
}
