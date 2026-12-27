package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/areebahmeddd/superbox/internal/probe"
)

const usage = `superbox-probe is started by superbox. It is not meant to be run by hand.

  superbox-probe hold [-for duration]    wait, so that "run" can be executed here
  superbox-probe run <request-json>      try every target once and print the result
  superbox-probe beacon [-for duration]  answer probes from boxes
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "superbox-probe:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("missing command\n\n" + strings.TrimSpace(usage))
	}

	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	limit := flags.Duration("for", 0, "exit after this long (0 means never)")
	switch args[0] {
	case "hold":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		ctx, cancel := atMost(ctx, *limit)
		defer cancel()
		<-ctx.Done()
		return nil
	case "run":
		if len(args) != 2 {
			return errors.New("run needs exactly one request")
		}
		var req probe.Request
		if err := json.Unmarshal([]byte(args[1]), &req); err != nil {
			return fmt.Errorf("read request: %w", err)
		}
		return json.NewEncoder(os.Stdout).Encode(probe.Run(ctx, req))
	case "beacon":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		ctx, cancel := atMost(ctx, *limit)
		defer cancel()
		return beacon(ctx)
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], strings.TrimSpace(usage))
	}
}

func atMost(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit == 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, limit)
}

func beacon(ctx context.Context) error {
	srv := &http.Server{
		Addr:              ":" + probe.BeaconPort,
		Handler:           probe.BeaconHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
