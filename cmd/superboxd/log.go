package main

import (
	"context"
	"log/slog"
	"strings"
)

// hangupFilter drops what net/http reports when a client connects and leaves before the TLS
// handshake. Load balancers do that every few seconds to see whether a server is up.
type hangupFilter struct{ slog.Handler }

func (f hangupFilter) Handle(ctx context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, "http: TLS handshake error") &&
		(strings.HasSuffix(r.Message, ": EOF") || strings.HasSuffix(r.Message, ": connection reset by peer")) {
		return nil
	}
	return f.Handler.Handle(ctx, r)
}
