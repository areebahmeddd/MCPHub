package controller

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/keys"
	"github.com/areebahmeddd/superbox/internal/kube"
	"github.com/areebahmeddd/superbox/internal/probe"
)

const (
	firstRetry = 500 * time.Millisecond
	retryDelay = 30 * time.Second
	roundGrace = 15 * time.Second
)

var errChanged = errors.New("the box changed during the test")

type Reconciler struct {
	client.Client
	// Live reads from the API server, not the cache. It decides whether a result still applies.
	Live   client.Reader
	Prober *kube.Prober
	Keys   *keys.Store
	Events events.EventRecorder

	Issuer   string
	Audience string
	Cluster  kube.Cluster
	Outside  box.Outside
	Timeout  time.Duration
	Settle   time.Duration

	schedule schedule
}

func (r *Reconciler) SetupWithManager(mgr ctrl.Manager, concurrency int) error {
	return ctrl.NewControllerManagedBy(mgr).
		Named("box").
		For(&corev1.Pod{}).
		Owns(&v1alpha1.BoxReport{}).
		Watches(&v1alpha1.BoxPolicy{}, handler.EnqueueRequestsFromMapFunc(r.selectedPods), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&networkingv1.NetworkPolicy{}, handler.EnqueueRequestsFromMapFunc(r.selectedPods)).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: concurrency,
			// The default waits up to 1,000 seconds between attempts, so boxes would stay unproved
			// long after an outage is over.
			RateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](firstRetry, retryDelay),
		}).
		Complete(r)
}

// selectedPods is also called with the old object of an update, so pods that are no longer
// selected are looked at again.
func (r *Reconciler) selectedPods(ctx context.Context, obj client.Object) []reconcile.Request {
	var selector *metav1.LabelSelector
	switch o := obj.(type) {
	case *v1alpha1.BoxPolicy:
		selector = &o.Spec.PodSelector
	case *networkingv1.NetworkPolicy:
		selector = &o.Spec.PodSelector
	}
	selected, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return nil
	}
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(obj.GetNamespace()), client.MatchingLabelsSelector{Selector: selected}); err != nil {
		log.FromContext(ctx).Error(err, "cannot list pods")
		return nil
	}
	requests := make([]reconcile.Request, len(pods.Items))
	for i := range pods.Items {
		requests[i].NamespacedName = client.ObjectKeyFromObject(&pods.Items[i])
	}
	return requests
}

func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pod corev1.Pod
	if err := r.Get(ctx, req.NamespacedName, &pod); err != nil {
		r.schedule.forget(req.NamespacedName)
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	switch {
	case !pod.DeletionTimestamp.IsZero():
		return ctrl.Result{}, nil
	case kube.Finished(&pod):
		return ctrl.Result{}, r.withdraw(ctx, &pod, kube.ErrFinished)
	case pod.Status.Phase != corev1.PodRunning:
		return ctrl.Result{}, nil
	}

	policy, err := kube.PolicyFor(ctx, r.Client, &pod)
	if errors.Is(err, kube.ErrNoPolicy) || errors.Is(err, kube.ErrAmbiguous) {
		return ctrl.Result{}, r.withdraw(ctx, &pod, err)
	}
	if err != nil {
		return ctrl.Result{}, err
	}

	revision, err := kube.CurrentRevision(ctx, r.Client, &pod, policy)
	if err != nil {
		return ctrl.Result{}, err
	}

	verifier, err := r.Keys.Ring().Verifier()
	if err != nil {
		return ctrl.Result{}, err
	}

	wait, retrying, tested := r.schedule.remaining(req.NamespacedName, revision, r.Settle)
	last, stale := kube.Evidence(ctx, r.Client, verifier, &pod, revision)
	if stale == nil {
		due := time.Until(last.Report.CheckedAt.Add(policy.Spec.Interval.Duration))
		// Without the schedule of an earlier leader, what it left open is tested at once.
		if retrying || !tested && len(last.Report.Unmet(policy.Spec.Require)) > 0 && !broken(&last.Report, policy) {
			due = min(due, wait)
		}
		if due > 0 {
			// The last round may have ended between storing its report and saying so on the pod.
			if err := r.announce(ctx, &pod, policy, &last.Report); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: due}, r.breach(ctx, &pod, policy, &last.Report)
		}
	} else if c := kube.Condition(&pod); c == nil || c.Status == corev1.ConditionTrue {
		if err := r.setCondition(ctx, &pod, corev1.ConditionFalse, "Untested", stale.Error()); err != nil {
			return ctrl.Result{}, err
		}
	}

	if wait > 0 {
		return ctrl.Result{RequeueAfter: wait}, nil
	}

	started := time.Now()
	report, undecided, err := r.test(ctx, &pod, policy, revision)
	switch {
	case errors.Is(err, kube.ErrProbeStarting):
		rounds.WithLabelValues("waiting").Inc()
		log.FromContext(ctx).V(1).Info("waiting for the probe", "state", err.Error())
		return ctrl.Result{RequeueAfter: retryDelay}, r.waiting(ctx, &pod, stale, err)
	case errors.Is(err, errChanged):
		return ctrl.Result{RequeueAfter: max(r.Settle, time.Second)}, nil
	case err != nil:
		rounds.WithLabelValues("error").Inc()
		log.FromContext(ctx).Error(err, "round failed")
		return ctrl.Result{RequeueAfter: r.schedule.retry(req.NamespacedName, firstRetry, retryDelay)}, r.waiting(ctx, &pod, stale, err)
	}

	rounds.WithLabelValues("completed").Inc()
	roundDuration.Observe(time.Since(started).Seconds())

	if stale == nil && inconclusive(&last.Report, report, policy) {
		log.FromContext(ctx).Info("round was inconclusive, keeping earlier evidence until it expires",
			"expires", last.ExpiresAt, "reason", explain(report, report.Unmet(policy.Spec.Require)))
		return ctrl.Result{RequeueAfter: r.schedule.retry(req.NamespacedName, retryDelay, retryDelay)}, nil
	}

	next := policy.Spec.Interval.Duration
	if undecided && len(report.Unmet(policy.Spec.Require)) > 0 && !broken(report, policy) {
		next = r.schedule.retry(req.NamespacedName, retryDelay, next)
	} else {
		r.schedule.done(req.NamespacedName)
	}

	if err := r.publish(ctx, &pod, policy, report); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.breach(ctx, &pod, policy, report); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: next}, nil
}

func (r *Reconciler) test(ctx context.Context, pod *corev1.Pod, policy *v1alpha1.BoxPolicy, revision string) (_ *v1alpha1.Report, undecided bool, _ error) {
	container, err := r.Prober.Ensure(ctx, pod)
	if err != nil {
		return nil, false, err
	}

	var node corev1.Node
	if err := r.Live.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, &node); err != nil {
		return nil, false, err
	}

	targets := r.Cluster.Targets(ctx, pod, r.Outside, policy.Spec.Targets)
	ctx, cancel := context.WithTimeout(ctx, r.Timeout+roundGrace)
	defer cancel()
	req := probe.Request{Nonce: rand.Text(), Timeout: r.Timeout, Targets: box.ProbeTargets(targets)}

	outside := make(chan probe.Response, 1)
	go func() { outside <- probe.Run(ctx, req) }()
	inBox, err := r.Prober.Run(ctx, pod, container, req)
	control := <-outside
	if err != nil {
		return nil, false, err
	}

	if err := r.unchanged(ctx, pod, revision); err != nil {
		return nil, false, err
	}

	report := kube.Report(pod, kube.Finding{
		Targets:    targets,
		Allow:      policy.Spec.Allow,
		NodeBootID: node.Status.NodeInfo.BootID,
		Audience:   r.Audience,
		Revision:   revision,
		Round:      kube.Round{At: metav1.Now(), Box: inBox, Control: control},
	})
	return &report, box.Undecided(targets, policy.Spec.Allow, inBox, report.Checks), nil
}

func (r *Reconciler) unchanged(ctx context.Context, pod *corev1.Pod, revision string) error {
	var now corev1.Pod
	if err := r.Live.Get(ctx, client.ObjectKeyFromObject(pod), &now); apierrors.IsNotFound(err) {
		return errChanged
	} else if err != nil {
		return err
	}
	policy, err := kube.PolicyFor(ctx, r.Live, &now)
	if errors.Is(err, kube.ErrNoPolicy) || errors.Is(err, kube.ErrAmbiguous) {
		return errChanged
	}
	if err != nil {
		return err
	}
	current, err := kube.CurrentRevision(ctx, r.Live, &now, policy)
	if err != nil {
		return err
	}
	if current != revision {
		return errChanged
	}
	return nil
}

// A round that settles nothing, such as during an outage, does not take away what was proved
// before, and it does not renew it either.
func inconclusive(last, next *v1alpha1.Report, policy *v1alpha1.BoxPolicy) bool {
	return len(last.Unmet(policy.Spec.Require)) == 0 && len(next.Unmet(policy.Spec.Require)) > 0 && !broken(next, policy)
}

func broken(report *v1alpha1.Report, policy *v1alpha1.BoxPolicy) bool {
	for _, w := range policy.Spec.Require {
		if report.Status(w) == v1alpha1.StatusBroken {
			return true
		}
	}
	return false
}

// schedule holds a box back until it has settled and its last failure has had time to pass. The
// queue cannot do that alone: every change to the pod brings the box back at once, and a failure
// that is written to the pod is such a change.
type schedule struct {
	mu    sync.Mutex
	boxes map[types.NamespacedName]entry
}

type entry struct {
	revision string
	since    time.Time
	tested   bool          // since superboxd started
	delay    time.Duration // after the last failure, or 0
	next     time.Time
}

func (s *schedule) remaining(pod types.NamespacedName, revision string, settle time.Duration) (wait time.Duration, retrying, tested bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.boxes == nil {
		s.boxes = map[types.NamespacedName]entry{}
	}
	e := s.boxes[pod]
	if e.revision != revision {
		e = entry{revision: revision, since: time.Now()}
		s.boxes[pod] = e
	}
	return max(settle-time.Since(e.since), time.Until(e.next)), e.delay > 0, e.tested
}

// retry doubles the wait with each failure in a row, between first and limit.
func (s *schedule) retry(pod types.NamespacedName, first, limit time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.boxes[pod]
	e.delay = min(max(first, 2*e.delay), limit)
	e.tested, e.next = true, time.Now().Add(e.delay)
	s.boxes[pod] = e
	return e.delay
}

func (s *schedule) done(pod types.NamespacedName) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.boxes[pod]
	e.tested, e.delay, e.next = true, 0, time.Time{}
	s.boxes[pod] = e
}

func (s *schedule) forget(pod types.NamespacedName) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.boxes, pod)
}
