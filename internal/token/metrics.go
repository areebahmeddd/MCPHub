package token

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

const (
	decisionIssued      = "issued"
	decisionWouldRefuse = "would_refuse"
	decisionRefused     = "refused"
	decisionRejected    = "rejected"
	decisionError       = "error"
)

var requests = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "superbox_token_requests_total",
	Help: "Token requests by decision. would_refuse counts tokens that Enforce mode would have refused, rejected counts callers and audiences that are not allowed, and error counts those that superbox could not decide.",
}, []string{"namespace", "decision"})

func init() { metrics.Registry.MustRegister(requests) }
