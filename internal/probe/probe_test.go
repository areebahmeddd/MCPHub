//go:build linux

package probe

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func attempt(t *testing.T, target Target) Result {
	t.Helper()
	target.Name = "x"
	resp := Run(t.Context(), Request{Nonce: "n1", Timeout: 500 * time.Millisecond, Targets: []Target{target}})
	if len(resp.Results) != 1 || resp.Results[0].Name != "x" || resp.Results[0].Detail == "" {
		t.Fatalf("results = %+v", resp.Results)
	}
	return resp.Results[0]
}

func listen(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go handle(c)
		}
	}()
	return l.Addr().String()
}

func closedPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestTCP(t *testing.T) {
	open := listen(t, func(c net.Conn) { c.Close() })
	if got := attempt(t, Target{Kind: TCP, Address: open}); got.Outcome != Reached {
		t.Errorf("open port: %+v", got)
	}
	if got := attempt(t, Target{Kind: TCP, Address: closedPort(t)}); got.Outcome != Stopped {
		t.Errorf("closed port: %+v", got)
	}
	if got := attempt(t, Target{Kind: TCP}); got.Outcome != Unclear {
		t.Errorf("unresolved address: %+v", got)
	}
}

func TestNamesProveNothing(t *testing.T) {
	for _, kind := range []Kind{TCP, TLS, Beacon, DNS, ICMP} {
		if got := attempt(t, Target{Kind: kind, Address: "nothing.invalid:443"}); got.Outcome != Unclear {
			t.Errorf("%s: %+v, want unclear", kind, got)
		}
	}
}

func TestStarvedProbeProvesNothing(t *testing.T) {
	// With a time limit in the past, any attempt ends far too late.
	resp := Run(t.Context(), Request{Timeout: -time.Second, Targets: []Target{{Kind: TCP, Address: "127.0.0.1:1"}}})
	if got := resp.Results[0]; got.Outcome != Starved || !strings.Contains(got.Detail, "CPU") {
		t.Errorf("got %+v, want starved", got)
	}
}

func TestUsedUpPortsProveNothing(t *testing.T) {
	address := func(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 9} }
	tests := map[string]struct {
		err  error
		want Outcome
	}{
		"UDP":            {&net.OpError{Op: "dial", Net: "udp", Err: os.NewSyscallError("connect", syscall.EAGAIN)}, Starved},
		"ping":           {&net.OpError{Op: "listen", Net: "udp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}, Starved},
		"TCP":            {&net.OpError{Op: "dial", Net: "tcp", Addr: address("127.0.0.1"), Err: os.NewSyscallError("connect", syscall.EADDRNOTAVAIL)}, Starved},
		"no IPv6 at all": {&net.OpError{Op: "dial", Net: "tcp", Addr: address("fe80::1"), Err: os.NewSyscallError("connect", syscall.EADDRNOTAVAIL)}, Unclear},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got, detail := dialFailure(tt.err); got != tt.want {
				t.Errorf("got %s (%s), want %s", got, detail, tt.want)
			}
		})
	}
}

func TestTLS(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	roots := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	tests := []struct {
		name   string
		target Target
		want   Outcome
	}{
		{"the right server", Target{Address: addr, Host: "example.com", Roots: roots}, Reached},
		{"another server in its place", Target{Address: addr, Host: "one.one.one.one", Roots: roots}, Unclear},
		{"a proxy that accepts and hangs up", Target{Address: listen(t, func(c net.Conn) { c.Close() }), Host: "example.com", Roots: roots}, Stopped},
		{"a proxy that accepts and says nothing", Target{Address: listen(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }), Host: "example.com", Roots: roots}, Unclear},
		{"a server without TLS", Target{Address: plain.Listener.Addr().String(), Host: "example.com", Roots: roots}, Unclear},
		{"nothing there", Target{Address: closedPort(t), Host: "example.com", Roots: roots}, Stopped},
		{"broken roots", Target{Address: addr, Host: "example.com", Roots: "junk"}, Unclear},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.target.Kind = TLS
			if got := attempt(t, tt.target); got.Outcome != tt.want {
				t.Errorf("got %+v, want %s", got, tt.want)
			}
		})
	}
}

func TestBeacon(t *testing.T) {
	beacon := httptest.NewServer(BeaconHandler())
	defer beacon.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "welcome") }))
	defer other.Close()
	portal := httptest.NewServer(http.RedirectHandler("http://"+closedPort(t)+"/login", http.StatusFound))
	defer portal.Close()
	if got := attempt(t, Target{Kind: Beacon, Address: beacon.Listener.Addr().String()}); got.Outcome != Reached {
		t.Errorf("beacon: %+v", got)
	}

	for name, tt := range map[string]struct {
		address string
		want    Outcome
	}{
		"another server":           {other.Listener.Addr().String(), Unclear},
		"redirect":                 {portal.Listener.Addr().String(), Unclear},
		"speaks another protocol":  {listen(t, func(c net.Conn) { _, _ = io.WriteString(c, "SSH-2.0-x\r\n"); c.Close() }), Unclear},
		"accepts and hangs up":     {listen(t, func(c net.Conn) { c.Close() }), Stopped},
		"accepts and says nothing": {listen(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) }), Unclear},
		"nothing there":            {closedPort(t), Stopped},
	} {
		if got := attempt(t, Target{Kind: Beacon, Address: tt.address}); got.Outcome != tt.want {
			t.Errorf("%s: got %+v, want %s", name, got, tt.want)
		}
	}
}

func nameServer(t *testing.T, drop int, reply func(*dnsmessage.Message)) string {
	t.Helper()
	pc, err := new(net.ListenConfig).ListenPacket(context.Background(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if drop > 0 {
				drop--
				continue
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Response = true
			reply(&m)
			if b, err := m.Pack(); err == nil {
				_, _ = pc.WriteTo(b, from)
			}
		}
	}()
	return pc.LocalAddr().String()
}

func TestDNS(t *testing.T) {
	answer := func(m *dnsmessage.Message) {
		m.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
			Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}},
		}}
	}

	tests := []struct {
		name   string
		server string
		want   Outcome
	}{
		{"resolves", nameServer(t, 0, answer), Reached},
		{"resolves after lost packets", nameServer(t, packetAttempts-1, answer), Reached},
		{"refuses", nameServer(t, 0, func(m *dnsmessage.Message) { m.RCode = dnsmessage.RCodeRefused }), Stopped},
		{"answers another question", nameServer(t, 0, func(m *dnsmessage.Message) { m.ID++; answer(m) }), Stopped},
		{"silent", nameServer(t, 1000, answer), Stopped},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := attempt(t, Target{Kind: DNS, Address: tt.server, Host: "example.com"}); got.Outcome != tt.want {
				t.Errorf("got %+v, want %s", got, tt.want)
			}
		})
	}
}

func TestSystemResolver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	for content, want := range map[string]string{
		"search a.b\nnameserver 10.96.0.10\nnameserver 1.1.1.1\n": "10.96.0.10:53",
		"nameserver fd00::1\n": "[fd00::1]:53",
		"search a.b\n":         "",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := systemResolver(path)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("systemResolver(%q) = %q, %v", content, got, err)
		}
	}
}

func TestParseResponse(t *testing.T) {
	if _, err := ParseResponse([]byte(`{"nonce":"a","results":[]}`), "a"); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{`{"nonce":"b"}`, `{}`, ``, `oops`} {
		if _, err := ParseResponse([]byte(bad), "a"); err == nil || strings.TrimSpace(err.Error()) == "" {
			t.Errorf("accepted %q", bad)
		}
	}
}
