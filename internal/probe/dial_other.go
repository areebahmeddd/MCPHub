//go:build !linux

package probe

import "net"

// The probe only runs on Linux.
var dialer net.Dialer
