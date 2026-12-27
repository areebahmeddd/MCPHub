package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func TestOutcome(t *testing.T) {
	const current = "sha256:1"
	for _, tt := range []struct {
		name     string
		status   v1alpha1.Status
		revision string
		expires  time.Duration
		want     string
	}{
		{"proved", v1alpha1.StatusProved, current, time.Hour, ""},
		{"broken", v1alpha1.StatusBroken, current, time.Hour, "network not proved"},
		{"changed", v1alpha1.StatusProved, "sha256:0", time.Hour, "changed"},
		{"expired", v1alpha1.StatusProved, current, -time.Second, "too old"},
	} {
		stored := &v1alpha1.BoxReport{
			ExpiresAt: metav1.NewTime(time.Now().Add(tt.expires)),
			Report:    v1alpha1.Report{Revision: tt.revision, Walls: []v1alpha1.WallResult{{Wall: v1alpha1.WallNetwork, Status: tt.status}}},
		}
		for mode, refused := range map[v1alpha1.Mode]string{v1alpha1.ModeEnforce: "would be refused: ", v1alpha1.ModeAudit: "Enforce mode would refuse it: "} {
			policy := &v1alpha1.BoxPolicy{Spec: v1alpha1.BoxPolicySpec{Mode: mode, Require: []v1alpha1.Wall{v1alpha1.WallNetwork}, Audiences: []string{"production"}}}
			got := outcome(policy, stored, current)
			if tt.want == "" && got != "A token request would succeed." || tt.want != "" && (!strings.Contains(got, refused) || !strings.Contains(got, tt.want)) {
				t.Errorf("%s in %s: %s", tt.name, mode, got)
			}
		}
	}
}

func TestOutcomeWithoutAudiences(t *testing.T) {
	if got := outcome(&v1alpha1.BoxPolicy{}, &v1alpha1.BoxReport{}, ""); !strings.Contains(got, "no audiences") {
		t.Errorf("got %q", got)
	}
}

func TestExplainWithoutInstallation(t *testing.T) {
	pod := &corev1.Pod{Namespace: "agents", Name: "a"}
	c := fake.NewClientBuilder().WithObjects(pod).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return &meta.NoKindMatchError{}
		},
	}).Build()
	err := explain(t.Context(), io.Discard, c, client.ObjectKeyFromObject(pod), "text")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("got %v, want a hint that superbox is not installed", err)
	}
}
