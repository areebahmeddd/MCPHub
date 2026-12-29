package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/keys"
	"github.com/areebahmeddd/superbox/internal/kube"
)

func TestWithdraw(t *testing.T) {
	for _, tt := range []struct {
		name       string
		pod        *corev1.Pod
		policies   []*v1alpha1.BoxPolicy
		wantReason string
		wantEvent  string
	}{
		{"finished", pod("a", corev1.PodSucceeded, corev1.ConditionTrue), []*v1alpha1.BoxPolicy{policy("p", agents)}, "Finished", "Normal Finished"},
		{"two policies from the start", pod("a", corev1.PodRunning, ""), []*v1alpha1.BoxPolicy{policy("p", agents), policy("q", agents)}, "Ambiguous", "Warning Ambiguous"},
		{"policy removed", pod("a", corev1.PodRunning, corev1.ConditionTrue), nil, "NoPolicy", "Normal NoPolicy"},
		{"never had a policy", pod("a", corev1.PodRunning, ""), nil, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			objects := []client.Object{tt.pod, &v1alpha1.BoxReport{Namespace: "agents", Name: "a"}}
			for _, p := range tt.policies {
				objects = append(objects, p)
			}
			c := newClient(t, objects...)
			recorder := events.NewFakeRecorder(5)
			r := &Reconciler{Client: c, Events: recorder}
			key := client.ObjectKeyFromObject(tt.pod)
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(t.Context(), key, &v1alpha1.BoxReport{}); client.IgnoreNotFound(err) != nil || err == nil {
				t.Errorf("the report is still there: %v", err)
			}
			var got corev1.Pod
			if err := c.Get(t.Context(), key, &got); err != nil {
				t.Fatal(err)
			}
			switch condition := kube.Condition(&got); {
			case tt.wantReason == "" && condition != nil:
				t.Errorf("condition = %+v, want none", condition)
			case tt.wantReason != "" && (condition == nil || condition.Status != corev1.ConditionFalse || condition.Reason != tt.wantReason):
				t.Errorf("condition = %+v, want %s", condition, tt.wantReason)
			}
			close(recorder.Events)
			if event := <-recorder.Events; !strings.HasPrefix(event, tt.wantEvent) || event != "" && tt.wantEvent == "" {
				t.Errorf("event = %q, want %q", event, tt.wantEvent)
			}
		})
	}
}

func TestWithdrawWithoutDeletingTheReport(t *testing.T) {
	refused := errors.New("refused")
	c := interceptor.NewClient(
		newClient(t, pod("a", corev1.PodRunning, corev1.ConditionTrue), &v1alpha1.BoxReport{Namespace: "agents", Name: "a"}).(client.WithWatch),
		interceptor.Funcs{Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return refused }},
	)
	r := &Reconciler{Client: c, Events: events.NewFakeRecorder(5)}
	key := client.ObjectKey{Namespace: "agents", Name: "a"}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); !errors.Is(err, refused) {
		t.Errorf("error = %v, want one that brings the pod back", err)
	}
	var got corev1.Pod
	if err := c.Get(t.Context(), key, &got); err != nil {
		t.Fatal(err)
	}
	if condition := kube.Condition(&got); condition.Status != corev1.ConditionFalse {
		t.Errorf("condition = %+v, want False", condition)
	}
}

func TestPublish(t *testing.T) {
	box, rules := pod("a", corev1.PodRunning, ""), policy("p", agents)
	rules.Spec.Interval.Duration = 5 * time.Minute
	rules.Spec.Require = []v1alpha1.Wall{v1alpha1.WallNetwork}
	c := newClient(t, box, rules)
	store, err := keys.Open(t.Context(), kubefake.NewClientset().CoreV1().Secrets("ns"), "keys", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	r := &Reconciler{Client: c, Keys: store, Events: events.NewFakeRecorder(5)}
	found := report(v1alpha1.StatusProved)
	found.Revision, found.CheckedAt = "sha256:1", metav1.NewTime(time.Now().Truncate(time.Second))
	if err := r.publish(t.Context(), box, rules, found); err != nil {
		t.Fatal(err)
	}

	verifier, err := store.Ring().Verifier()
	if err != nil {
		t.Fatal(err)
	}

	record, err := kube.Evidence(t.Context(), c, verifier, box, "sha256:1")
	if err != nil {
		t.Fatal(err)
	}

	if want := found.CheckedAt.Add(10 * time.Minute); !record.ExpiresAt.Time.Equal(want) {
		t.Errorf("proof expires at %s, want %s", record.ExpiresAt, want)
	}

	if condition := kube.Condition(box); condition == nil || condition.Status != corev1.ConditionTrue {
		t.Errorf("condition = %+v", condition)
	}
}

func TestConditionCatchesUpWithTheReport(t *testing.T) {
	box, rules := pod("a", corev1.PodRunning, ""), policy("p", agents)
	rules.Spec.Interval.Duration, rules.Spec.Require = time.Hour, []v1alpha1.Wall{v1alpha1.WallNetwork}
	c := newClient(t, box, rules)
	store, err := keys.Open(t.Context(), kubefake.NewClientset().CoreV1().Secrets("ns"), "keys", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	r := &Reconciler{Client: c, Keys: store, Events: events.NewFakeRecorder(5)}
	found := report(v1alpha1.StatusBroken)
	found.CheckedAt = metav1.Now()
	if found.Revision, err = kube.CurrentRevision(t.Context(), c, box, rules); err != nil {
		t.Fatal(err)
	}

	if err := r.publish(t.Context(), box, rules, found); err != nil {
		t.Fatal(err)
	}

	// As if superboxd had stopped before it could tell the pod.
	kube.Condition(box).Status = corev1.ConditionTrue
	if err := c.Status().Update(t.Context(), box); err != nil {
		t.Fatal(err)
	}

	key := client.ObjectKeyFromObject(box)
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}

	if err := c.Get(t.Context(), key, box); err != nil {
		t.Fatal(err)
	}

	if got := kube.Condition(box); got.Status != corev1.ConditionFalse || got.Reason != "NotProved" {
		t.Errorf("condition = %+v", got)
	}
}

func TestBreach(t *testing.T) {
	const (
		proved, unproved, open = v1alpha1.StatusProved, v1alpha1.StatusUnproved, v1alpha1.StatusBroken
		keep, remove           = v1alpha1.BreachReport, v1alpha1.BreachDelete
	)
	for _, tt := range []struct {
		mode    v1alpha1.Mode
		action  v1alpha1.BreachAction
		network v1alpha1.Status
		deleted bool
	}{
		{v1alpha1.ModeEnforce, remove, open, true},
		{v1alpha1.ModeEnforce, remove, unproved, false},
		{v1alpha1.ModeEnforce, remove, proved, false},
		{v1alpha1.ModeEnforce, keep, open, false},
		{v1alpha1.ModeAudit, remove, open, false},
	} {
		box, rules := pod("a", corev1.PodRunning, ""), policy("p", agents)
		rules.Spec.Mode, rules.Spec.OnBreach, rules.Spec.Require = tt.mode, tt.action, []v1alpha1.Wall{v1alpha1.WallNetwork}
		r := &Reconciler{Client: newClient(t, box), Events: events.NewFakeRecorder(5)}
		if err := r.breach(t.Context(), box, rules, report(tt.network)); err != nil {
			t.Fatal(err)
		}
		if err := r.Get(t.Context(), client.ObjectKeyFromObject(box), &corev1.Pod{}); (err != nil) != tt.deleted {
			t.Errorf("%s, %s, network %s: deleted = %v, want %v", tt.mode, tt.action, tt.network, err != nil, tt.deleted)
		}
	}
}

func TestExplain(t *testing.T) {
	r := report(v1alpha1.StatusBroken)
	got := explain(r, []v1alpha1.Wall{v1alpha1.WallNetwork})
	if got != "network is broken: because" {
		t.Errorf("got %q", got)
	}
	r.Walls[0].Reasons = []string{strings.Repeat("é", 1000)}
	got = explain(r, []v1alpha1.Wall{v1alpha1.WallNetwork})
	if len(got) > 1024 || !utf8.ValidString(got) {
		t.Errorf("%d bytes, valid = %v", len(got), utf8.ValidString(got))
	}
}
