package controller

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/kube"
)

var (
	rounds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "superbox_rounds_total",
		Help: "Rounds of tests by result.",
	}, []string{"result"})
	roundDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "superbox_round_duration_seconds",
		Help:    "Time taken to test one box.",
		Buckets: []float64{0.5, 1, 2, 3, 4, 5, 7.5, 10, 15, 20},
	})
)

func init() { metrics.Registry.MustRegister(rounds, roundDuration) }

// WallCollector reads the cache on every scrape, so it cannot drift from what is stored there.
type WallCollector struct{ Client client.Reader }

var wallsDesc = prometheus.NewDesc("superbox_boxes",
	"Boxes by namespace, wall and status.", []string{"namespace", "wall", "status"}, nil)

func (WallCollector) Describe(ch chan<- *prometheus.Desc) { ch <- wallsDesc }

func (c WallCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var reports v1alpha1.BoxReportList
	var pods corev1.PodList
	if err := errors.Join(c.Client.List(ctx, &reports), c.Client.List(ctx, &pods)); err != nil {
		slog.ErrorContext(ctx, "cannot count boxes", "error", err)
		return
	}

	type key struct {
		namespace string
		wall      v1alpha1.Wall
		status    v1alpha1.Status
	}

	counts := map[key]int{}
	count := func(namespace string, report *v1alpha1.Report, current bool) {
		for _, wall := range v1alpha1.Walls {
			status := report.Status(wall)
			if status == v1alpha1.StatusProved && !current {
				status = v1alpha1.StatusUnproved
			}
			counts[key{namespace, wall, status}]++
		}
	}

	// A box that cannot be tested may have no report, or one from before it changed.
	untested := map[client.ObjectKey]bool{}
	for i := range pods.Items {
		c := kube.Condition(&pods.Items[i])
		untested[client.ObjectKeyFromObject(&pods.Items[i])] = c != nil && (c.Reason == "Untested" || c.Reason == "Ambiguous")
	}

	now := time.Now()
	for i := range reports.Items {
		r := &reports.Items[i]
		pod := client.ObjectKeyFromObject(r)
		// A report can outlive its pod for a while.
		if changed, exists := untested[pod]; exists {
			count(r.Namespace, &r.Report, !changed && now.Before(r.ExpiresAt.Time))
			delete(untested, pod)
		}
	}
	for pod, never := range untested {
		if never {
			count(pod.Namespace, &v1alpha1.Report{}, false)
		}
	}

	for k, n := range counts {
		ch <- prometheus.MustNewConstMetric(wallsDesc, prometheus.GaugeValue, float64(n), k.namespace, string(k.wall), string(k.status))
	}
}
