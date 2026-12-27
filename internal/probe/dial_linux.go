package probe

import (
	"net"
	"strings"
	"syscall"
)

// The box may lower the number of hops its packets are allowed by default, so that those of the
// probe never arrive. The agent can raise it for its own, and so does the probe.
var dialer = net.Dialer{Control: func(network, _ string, conn syscall.RawConn) error {
	level, option := syscall.IPPROTO_IP, syscall.IP_TTL
	if strings.HasSuffix(network, "6") {
		level, option = syscall.IPPROTO_IPV6, syscall.IPV6_UNICAST_HOPS
	}
	var failed error
	if err := conn.Control(func(fd uintptr) { failed = syscall.SetsockoptInt(int(fd), level, option, maxHops) }); err != nil {
		return err
	}
	return failed
}}
