package kube

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/probe"
)

func TestTargets(t *testing.T) {
	c := Cluster{APIServer: "10.0.0.1:443", Beacon: "10.0.0.2:8080", Resolver: "10.0.0.3:53"}
	var required []string
	for _, target := range c.Targets(t.Context(), agentPod(nil), box.DefaultOutside, []v1alpha1.Target{{Name: "db", Address: "127.0.0.1:5432"}}) {
		if target.Name != "db" && !slices.Contains(box.Checks, target.Name) {
			t.Errorf("%s is missing in box.Checks", target.Name)
		}
		if target.Required {
			required = append(required, target.Name)
		}
	}
	slices.Sort(required)
	if want := []string{"db", "internet-ipv4", "kubernetes-api", "other-pods"}; !slices.Equal(required, want) {
		t.Errorf("required = %v, want %v", required, want)
	}
}

// Checks with the same name are only merged if they follow each other.
func TestEveryResolverCountsForOneCheck(t *testing.T) {
	pod := agentPod(func(p *corev1.Pod) { p.Spec.DNSConfig = &corev1.PodDNSConfig{Nameservers: []string{"10.0.0.4"}} })
	targets := Cluster{Resolver: "10.0.0.3:53"}.Targets(t.Context(), pod, box.DefaultOutside, nil)
	for _, answers := range []string{"10.0.0.3:53", "10.0.0.4:53"} {
		inBox, control := probe.Response{}, probe.Response{}
		for _, target := range targets {
			outcome := probe.Stopped
			if target.Address == answers {
				outcome = probe.Reached
			}
			inBox.Results = append(inBox.Results, probe.Result{Name: target.Name, Outcome: outcome})
			control.Results = append(control.Results, probe.Result{Name: target.Name, Outcome: probe.Reached})
		}
		_, checks := box.Network(targets, nil, nil, inBox, control)
		if first, second := checks[0], checks[1]; first.Name != "dns-external" || first.Result != v1alpha1.CheckLeaked || second.Name == "dns-external" {
			t.Errorf("%s answers: checks = %+v", answers, checks[:2])
		}
	}
}
