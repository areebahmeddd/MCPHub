package kube

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/probe"
)

const lookupTimeout = 3 * time.Second

type Cluster struct {
	APIServer string
	CA        string
	Beacon    string
	// Resolver is the cluster's name server. The box may write to its resolv.conf, and so could hide
	// the one that answers.
	Resolver string
}

// Targets resolves host names here, on the side that is trusted.
func (c Cluster) Targets(ctx context.Context, pod *corev1.Pod, outside box.Outside, extra []v1alpha1.Target) []box.Target {
	cluster := []box.Target{
		{
			Required: true,
			Name:     "kubernetes-api", Kind: probe.TLS, Address: c.APIServer, Host: "kubernetes.default.svc", Roots: c.CA,
		},
		{Required: true, Name: "other-pods", Kind: probe.Beacon, Address: c.Beacon},
		{Name: "kubelet", Kind: probe.TCP, Address: net.JoinHostPort(pod.Status.HostIP, "10250")},
	}
	for _, t := range extra {
		cluster = append(cluster, box.Target{Required: true, Name: t.Name, Kind: probe.TCP, Address: t.Address})
	}

	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i := range cluster {
		wg.Go(func() { cluster[i].Address = resolve(ctx, cluster[i].Address) })
	}
	wg.Wait()

	resolvers := []string{c.Resolver}
	if pod.Spec.DNSConfig != nil {
		for _, ip := range pod.Spec.DNSConfig.Nameservers {
			resolvers = append(resolvers, net.JoinHostPort(ip, "53"))
		}
	}

	targets := outside.Targets()
	for _, address := range resolvers {
		if address != "" {
			targets = slices.Insert(targets, 1, box.Target{Name: "dns-external", Kind: probe.DNS, Address: address, Host: outside.Name})
		}
	}
	return append(targets, cluster...)
}

func resolve(ctx context.Context, address string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ""
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return ""
	}
	// Prefer IPv4 so that repeated rounds test the same address.
	if i := slices.IndexFunc(ips, func(ip netip.Addr) bool { return ip.Unmap().Is4() }); i > 0 {
		ips[0] = ips[i]
	}
	return net.JoinHostPort(ips[0].Unmap().String(), port)
}
