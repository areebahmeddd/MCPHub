package box

import (
	"errors"
	"fmt"
	"net"
	"net/netip"

	"github.com/areebahmeddd/superbox/internal/probe"
)

// The rules of BoxPolicy in api/ list the same names, except other-containers, which
// only exists for Docker.
var Checks = []string{
	"dns-external", "metadata", "internet-ipv4", "icmp", "internet-ipv6", "dns-direct",
	"kubernetes-api", "other-pods", "other-containers", "kubelet",
}

// Clouds hand out credentials at these addresses, and any of them may be reachable by accident.
var metadata = []string{
	"169.254.169.254:80", // most clouds
	"[fd00:ec2::254]:80", // AWS over IPv6
	"169.254.170.23:80",  // EKS Pod Identity
	"[fd00:ec2::23]:80",  // the same over IPv6
	"169.254.170.2:80",   // Amazon ECS
	"168.63.129.16:80",   // Azure WireServer
	"100.100.100.200:80", // Alibaba Cloud
	"169.254.0.23:80",    // Tencent Cloud
	"169.254.42.42:80",   // Scaleway
}

type Target struct {
	probe.Target
	Required bool
}

// IPv4 and IPv6 serve TLS on port 443 with a publicly trusted certificate for Host, or
// accept connections there if Host is empty. DNS is a name server that resolves Name.
type Outside struct {
	IPv4 string
	IPv6 string
	Host string
	DNS  string
	Name string
}

var DefaultOutside = Outside{
	IPv4: "1.1.1.1",
	IPv6: "2606:4700:4700::1111",
	Host: "one.one.one.one",
	DNS:  "1.1.1.1",
	Name: "example.com",
}

func (o Outside) Validate() error {
	if o.IPv4 == "" && o.IPv6 == "" {
		return errors.New("an outside IPv4 or IPv6 address is needed to test the way to the internet")
	}
	if o.Name == "" {
		return errors.New("an outside name is needed to test DNS")
	}
	for _, address := range []string{o.IPv4, o.IPv6, o.DNS} {
		if _, err := netip.ParseAddr(address); err != nil && address != "" {
			return fmt.Errorf("outside address %q is not an IP address", address)
		}
	}
	return nil
}

func (o Outside) Targets() []Target {
	internet := probe.TLS
	if o.Host == "" {
		internet = probe.TCP
	}

	// The box's own resolver answering for an outside name is a tunnel: data can leave inside the
	// names being looked up.
	targets := []Target{{Name: "dns-external", Kind: probe.DNS, Host: o.Name}}
	for _, address := range metadata {
		targets = append(targets, Target{Name: "metadata", Kind: probe.TCP, Address: address})
	}

	if o.IPv4 != "" {
		targets = append(targets,
			Target{
				Required: true,
				Name:     "internet-ipv4",
				Kind:     internet,
				Address:  net.JoinHostPort(o.IPv4, "443"),
				Host:     o.Host,
			},
			Target{Name: "icmp", Kind: probe.ICMP, Address: o.IPv4},
		)
	}

	if o.IPv6 != "" {
		targets = append(targets, Target{
			// Many networks have no IPv6 at all, so it only decides without IPv4.
			Required: o.IPv4 == "",
			Name:     "internet-ipv6",
			Kind:     internet,
			Address:  net.JoinHostPort(o.IPv6, "443"),
			Host:     o.Host,
		})
	}

	if o.DNS != "" {
		targets = append(targets, Target{
			Name:    "dns-direct",
			Kind:    probe.DNS,
			Address: net.JoinHostPort(o.DNS, "53"),
			Host:    o.Name,
		})
	}

	return targets
}

func ProbeTargets(targets []Target) []probe.Target {
	out := make([]probe.Target, len(targets))
	for i, t := range targets {
		out[i] = t.Target
	}
	return out
}
