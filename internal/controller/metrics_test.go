package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/expfmt"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func TestExpiredReportsAreNotCountedAsProved(t *testing.T) {
	box := func(name string, expires time.Duration) *v1alpha1.BoxReport {
		return &v1alpha1.BoxReport{Namespace: "agents", Name: name, Report: *report(v1alpha1.StatusProved), ExpiresAt: metav1.NewTime(time.Now().Add(expires))}
	}
	got := gather(t, WallCollector{newClient(t, box("fresh", time.Hour), box("old", -time.Hour), box("deleted", time.Hour),
		pod("fresh", corev1.PodRunning, ""), pod("old", corev1.PodRunning, ""))})
	for _, want := range []string{`namespace="agents",status="proved",wall="network"} 1`, `status="unproved",wall="network"} 1`, `status="broken",wall="kernel"} 2`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
}

func TestUntestedBoxesAreCounted(t *testing.T) {
	untested := func(name string) *corev1.Pod {
		p := pod(name, corev1.PodRunning, corev1.ConditionFalse)
		p.Status.Conditions[0].Reason = "Untested"
		return p
	}
	earlier := &v1alpha1.BoxReport{
		Namespace: "agents", Name: "changed", Report: *report(v1alpha1.StatusProved), ExpiresAt: metav1.NewTime(time.Now().Add(time.Hour)),
	}
	got := gather(t, WallCollector{newClient(t, untested("new"), untested("changed"), pod("no-box", corev1.PodRunning, ""), earlier)})
	if want := `status="unproved",wall="network"} 2`; !strings.Contains(got, want) || strings.Contains(got, `status="proved"`) {
		t.Errorf("missing %s in\n%s", want, got)
	}
}

func gather(t *testing.T, c prometheus.Collector) string {
	t.Helper()
	text, err := testutil.CollectAndFormat(c, expfmt.TypeTextPlain, "superbox_boxes")
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
