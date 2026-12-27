package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestHangupFilter(t *testing.T) {
	var b bytes.Buffer
	log := slog.NewLogLogger(hangupFilter{slog.NewJSONHandler(&b, nil)}, slog.LevelWarn)
	log.Print("http: TLS handshake error from 10.0.0.1:5407: EOF")
	log.Print("http: TLS handshake error from 10.0.0.1:5407: read tcp 10.0.0.2:8443->10.0.0.1:5407: read: connection reset by peer")
	if b.Len() > 0 {
		t.Errorf("health checks were logged: %s", b.String())
	}
	log.Print("http: TLS handshake error from 10.0.0.1:5407: remote error: tls: bad certificate")
	log.Print("http: panic serving 10.0.0.1:5407: EOF")
	if got := strings.Count(b.String(), `"level":"WARN"`); got != 2 {
		t.Errorf("%d of 2 real problems were logged: %s", got, b.String())
	}
}
