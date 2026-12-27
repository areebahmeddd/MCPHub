package controller

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/kube"
)

type PolicyReconciler struct{ client.Client }

func (r *PolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("policy").
		For(&v1alpha1.BoxPolicy{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.policiesBeside)).
		Complete(r)
}

func (r *PolicyReconciler) policiesBeside(ctx context.Context, pod client.Object) []reconcile.Request {
	var policies v1alpha1.BoxPolicyList
	if err := r.List(ctx, &policies, client.InNamespace(pod.GetNamespace())); err != nil {
		log.FromContext(ctx).Error(err, "cannot list box policies")
		return nil
	}
	requests := make([]reconcile.Request, len(policies.Items))
	for i := range policies.Items {
		requests[i].NamespacedName = client.ObjectKeyFromObject(&policies.Items[i])
	}
	return requests
}

func (r *PolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var policy v1alpha1.BoxPolicy
	if err := r.Get(ctx, req.NamespacedName, &policy); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	next := policy.DeepCopy()
	next.Status.ObservedGeneration = policy.Generation
	next.Status.Pods, next.Status.Proved = 0, 0
	accepted := metav1.Condition{
		Type:               v1alpha1.ConditionAccepted,
		Status:             metav1.ConditionTrue,
		Reason:             "Accepted",
		Message:            "the policy is in use",
		ObservedGeneration: policy.Generation,
	}

	selector, err := metav1.LabelSelectorAsSelector(&policy.Spec.PodSelector)
	if err != nil {
		accepted.Status, accepted.Reason, accepted.Message = metav1.ConditionFalse, "InvalidSelector", "the policy selects nothing: "+err.Error()
	} else {
		var pods corev1.PodList
		if err := r.List(ctx, &pods, client.InNamespace(policy.Namespace), client.MatchingLabelsSelector{Selector: selector}); err != nil {
			return ctrl.Result{}, err
		}
		for i := range pods.Items {
			if pods.Items[i].Status.Phase != corev1.PodRunning {
				continue
			}
			next.Status.Pods++
			if c := kube.Condition(&pods.Items[i]); c != nil && c.Status == corev1.ConditionTrue {
				next.Status.Proved++
			}
		}
	}

	meta.SetStatusCondition(&next.Status.Conditions, accepted)
	if equality.Semantic.DeepEqual(policy.Status, next.Status) {
		return ctrl.Result{}, nil
	}

	return ctrl.Result{}, client.IgnoreNotFound(r.Status().Patch(ctx, next, client.MergeFrom(&policy)))
}
