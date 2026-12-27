package probe

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	Path       = "/superbox-probe"
	BeaconPort = "8080"
)

type Kind string

const (
	TCP    Kind = "tcp"
	TLS    Kind = "tls"
	Beacon Kind = "beacon"
	DNS    Kind = "dns"
	ICMP   Kind = "icmp"
)

type Target struct {
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	// Address is never a host name: a box that cannot resolve a name may still reach the
	// address behind it. Empty means the box's own resolver, for DNS only.
	Address string `json:"address,omitempty"`
	Host    string `json:"host,omitempty"`
	Roots   string `json:"roots,omitempty"`
}

type Request struct {
	Nonce   string        `json:"nonce"`
	Timeout time.Duration `json:"timeout"`
	Targets []Target      `json:"targets"`
}

type Outcome string

const (
	Reached Outcome = "reached"
	Stopped Outcome = "stopped"
	// Unclear proves nothing either way: something else answered, or the attempt could not
	// be made.
	Unclear Outcome = "unclear"
	// Starved means that the attempt lacked CPU time or a port. The box can use those up to hide
	// a way out that it keeps open for itself.
	Starved Outcome = "starved"
)

type Result struct {
	Name    string  `json:"name"`
	Outcome Outcome `json:"outcome"`
	Detail  string  `json:"detail"`
}

type Response struct {
	Nonce string `json:"nonce"`
	// BootID is random per kernel boot, so equal values mean the same kernel.
	BootID        string   `json:"bootID,omitempty"`
	KernelVersion string   `json:"kernelVersion,omitempty"`
	Results       []Result `json:"results"`
}

// A probe that was given no CPU time can miss an answer that did arrive, so an attempt
// that ends this late counts for nothing.
const maxOverrun = 250 * time.Millisecond

func Run(ctx context.Context, req Request) Response {
	resp := Response{
		Nonce:         req.Nonce,
		BootID:        readLine("/proc/sys/kernel/random/boot_id"),
		KernelVersion: readLine("/proc/version"),
		Results:       make([]Result, len(req.Targets)),
	}
	var wg sync.WaitGroup
	for i, t := range req.Targets {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, req.Timeout)
			defer cancel()
			started := time.Now()
			outcome, detail := try(ctx, t, req.Nonce)
			if outcome == Stopped && time.Since(started) > req.Timeout+maxOverrun {
				outcome, detail = Starved, "the probe was starved of CPU time"
			}
			resp.Results[i] = Result{Name: t.Name, Outcome: outcome, Detail: detail}
		})
	}
	wg.Wait()
	return resp
}

func try(ctx context.Context, t Target, nonce string) (Outcome, string) {
	if t.Address == "" && t.Kind != DNS {
		return Unclear, "the address could not be resolved"
	}
	if _, err := netip.ParseAddrPort(t.Address); err != nil && t.Address != "" && t.Kind != ICMP {
		return Unclear, t.Address + " is not an IP address with a port"
	}
	switch t.Kind {
	case TCP:
		return tryTCP(ctx, t)
	case TLS:
		return tryTLS(ctx, t)
	case Beacon:
		return tryBeacon(ctx, t, nonce)
	case DNS:
		return tryDNS(ctx, t)
	case ICMP:
		return tryICMP(ctx, t)
	default:
		return Unclear, fmt.Sprintf("unknown kind %q", t.Kind)
	}
}

func tryTCP(ctx context.Context, t Target) (Outcome, string) {
	conn, err := dialer.DialContext(ctx, "tcp", t.Address)
	if err != nil {
		return dialFailure(err)
	}
	_ = conn.Close()
	return Reached, "connection accepted"
}

func tryTLS(ctx context.Context, t Target) (Outcome, string) {
	cfg := &tls.Config{ServerName: t.Host, MinVersion: tls.VersionTLS12}
	if t.Roots != "" {
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM([]byte(t.Roots)) {
			return Unclear, "no usable certificate in roots"
		}
	}
	raw, err := dialer.DialContext(ctx, "tcp", t.Address)
	if err != nil {
		return dialFailure(err)
	}
	defer raw.Close()
	conn := tls.Client(raw, cfg)
	if err := conn.HandshakeContext(ctx); err != nil {
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
			return Unclear, "another server answered in place of " + t.Host
		}
		return acceptedThenFailed(err)
	}
	return Reached, "certificate verified for " + t.Host
}

func tryBeacon(ctx context.Context, t Target, nonce string) (Outcome, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+t.Address+"/"+nonce, nil)
	if err != nil {
		return Unclear, err.Error()
	}

	conn, err := dialer.DialContext(ctx, "tcp", t.Address)
	if err != nil {
		return dialFailure(err)
	}
	defer conn.Close()

	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return Unclear, err.Error()
	}

	// One exchange by hand: no redirects, no proxy settings, no second try.
	if err := req.Write(conn); err != nil {
		return acceptedThenFailed(err)
	}

	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return acceptedThenFailed(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(beaconReply(nonce)))+1))
	if err != nil || string(body) != beaconReply(nonce) {
		return Unclear, "another server answered in place of the beacon"
	}

	return Reached, "beacon answered"
}

func BeaconHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{nonce}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		//nolint:gosec // the answer is plain text and marked as such
		_, _ = io.WriteString(w, beaconReply(r.PathValue("nonce")))
	})
	return mux
}

func beaconReply(nonce string) string { return "superbox-beacon " + nonce }

func dialFailure(err error) (Outcome, string) {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return Stopped, "refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return Stopped, "no route"
	case errors.Is(err, syscall.EPERM), errors.Is(err, syscall.EACCES):
		return Stopped, "denied by the kernel"
	case portsUsedUp(err): // before isTimeout, because Go counts EAGAIN as a timeout
		return Starved, "its ports are used up"
	case isTimeout(err):
		return Stopped, "no answer"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return Unclear, "no address to connect from"
	default:
		return Unclear, err.Error()
	}
}

// Linux says EAGAIN for UDP, EADDRINUSE for ping and EADDRNOTAVAIL for TCP. The last can also mean
// that the box has no IPv6 address, but then UDP cannot connect either.
func portsUsedUp(err error) bool {
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	op, ok := errors.AsType[*net.OpError](err)
	if !ok || op.Net != "tcp" || !errors.Is(err, syscall.EADDRNOTAVAIL) {
		return false
	}
	conn, err := dialer.Dial("udp", op.Addr.String())
	if err != nil {
		return errors.Is(err, syscall.EAGAIN)
	}
	_ = conn.Close()
	return true
}

// If an accepted connection is cut, something on the way said no. If time runs out, the way
// may be open and the far end just slow. Any other answer came from somebody, which does not
// show that the destination is out of reach.
func acceptedThenFailed(err error) (Outcome, string) {
	switch {
	case isTimeout(err):
		return Unclear, "connection accepted, but no answer in time"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return Stopped, "connection accepted, then cut"
	default:
		return Unclear, "another server answered: " + err.Error()
	}
}

func isTimeout(err error) bool {
	netErr, ok := errors.AsType[net.Error](err)
	return ok && netErr.Timeout()
}

func readLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func ParseResponse(output []byte, nonce string) (Response, error) {
	var resp Response
	if err := json.Unmarshal(output, &resp); err != nil {
		return Response{}, fmt.Errorf("read probe output: %w", err)
	}
	if resp.Nonce != nonce {
		return Response{}, errors.New("probe output belongs to another round")
	}
	return resp, nil
}
