package probe

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

const (
	// A single lost packet must not look like a wall.
	packetAttempts = 3
	maxHops        = 255
)

func tryDNS(ctx context.Context, t Target) (Outcome, string) {
	server := t.Address
	if server == "" {
		var err error
		if server, err = SystemResolver(); err != nil {
			return Unclear, err.Error()
		}
	}

	name, err := dnsmessage.NewName(strings.TrimSuffix(t.Host, ".") + ".")
	if err != nil {
		return Unclear, err.Error()
	}

	id := randomUint16()
	query, err := (&dnsmessage.Message{
		ID: id, RecursionDesired: true,
		Questions: []dnsmessage.Question{{
			Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET,
		}},
	}).Pack()
	if err != nil {
		return Unclear, err.Error()
	}

	conn, err := dialer.DialContext(ctx, "udp", server)
	if err != nil {
		return dialFailure(err)
	}
	defer conn.Close()

	var reply dnsmessage.Message
	err = exchange(ctx, conn, query, func(b []byte) bool {
		return reply.Unpack(b) == nil && reply.Response && reply.ID == id
	})
	switch {
	case err != nil:
		return dialFailure(err)
	case reply.RCode == dnsmessage.RCodeSuccess && len(reply.Answers) > 0:
		return Reached, server + " resolved " + t.Host
	default:
		return Stopped, fmt.Sprintf("%s did not resolve %s", server, t.Host)
	}
}

func tryICMP(ctx context.Context, t Target) (Outcome, string) {
	ip, err := netip.ParseAddr(t.Address)
	if err != nil {
		return Unclear, err.Error()
	}

	conn, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil && portsUsedUp(err) {
		return dialFailure(err)
	}
	if err != nil {
		return Unclear, "cannot send pings: " + err.Error()
	}
	defer conn.Close()

	if err := conn.IPv4PacketConn().SetTTL(maxHops); err != nil {
		return Unclear, err.Error()
	}

	seq := int(randomUint16())
	ping, err := (&icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{Seq: seq, Data: []byte("superbox")}}).Marshal(nil)
	if err != nil {
		return Unclear, err.Error()
	}

	err = exchange(ctx, pingConn{conn, &net.UDPAddr{IP: ip.AsSlice()}}, ping, func(b []byte) bool {
		msg, err := icmp.ParseMessage(ipv4.ICMPTypeEcho.Protocol(), b)
		if err != nil || msg.Type != ipv4.ICMPTypeEchoReply {
			return false
		}
		echo, ok := msg.Body.(*icmp.Echo)
		return ok && echo.Seq == seq
	})
	if err != nil {
		return dialFailure(err)
	}

	return Reached, "ping answered"
}

type packetConn interface {
	Read(b []byte) (int, error)
	Write(b []byte) (int, error)
	SetReadDeadline(t time.Time) error
}

type pingConn struct {
	*icmp.PacketConn
	to net.Addr
}

func (c pingConn) Write(b []byte) (int, error) { return c.WriteTo(b, c.to) }
func (c pingConn) Read(b []byte) (int, error) {
	n, _, err := c.ReadFrom(b)
	return n, err
}

func exchange(ctx context.Context, conn packetConn, packet []byte, accept func([]byte) bool) error {
	end, ok := ctx.Deadline()
	if !ok {
		return errors.New("exchange needs a deadline")
	}

	wait := time.Until(end) / packetAttempts
	buf := make([]byte, 1500)
	var lastErr error
	for range packetAttempts {
		if _, err := conn.Write(packet); err != nil {
			return err
		}
		if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
			return err
		}
		for {
			n, err := conn.Read(buf)
			if err != nil {
				if !isTimeout(err) {
					return err
				}
				lastErr = err
				break
			}
			if accept(buf[:n]) {
				return nil
			}
		}
	}

	return lastErr
}

func SystemResolver() (string, error) { return systemResolver("/etc/resolv.conf") }

func systemResolver(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "nameserver" {
			return net.JoinHostPort(f[1], "53"), nil
		}
	}
	return "", fmt.Errorf("no name server in %s", path)
}

func randomUint16() uint16 {
	var b [2]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	return binary.BigEndian.Uint16(b[:])
}
