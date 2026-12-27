package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/areebahmeddd/superbox/internal/render"
	"github.com/areebahmeddd/superbox/internal/version"
)

var errUnmet = errors.New("a required wall is not proved")

func main() {
	lipgloss.EnableLegacyWindowsANSI(os.Stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	err := newRootCommand().ExecuteContext(ctx)
	interrupted := ctx.Err() != nil
	stop()
	switch {
	case interrupted && err != nil:
		fmt.Fprintln(os.Stderr, "superbox: interrupted")
		os.Exit(130)
	case errors.Is(err, errUnmet):
		fmt.Fprintln(os.Stderr, "superbox:", cleanLines(err))
		os.Exit(2)
	case err != nil:
		fmt.Fprintln(os.Stderr, "superbox:", cleanLines(err))
		os.Exit(1)
	}
}

// Errors can quote text from the cluster.
func cleanLines(err error) string {
	lines := strings.Split(strings.ReplaceAll(err.Error(), "\t", "  "), "\n")
	for i := range lines {
		lines[i] = render.Clean(lines[i])
	}
	return strings.Join(lines, "\n")
}

func newRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "superbox",
		Short: "Test an agent's sandbox from the inside",
		Long: `superbox tests the sandbox an agent runs in by trying to get out of it, and
says which of its four walls hold: network, kernel, files and keys.`,
		Version:       version.Version(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newXrayCommand(), newExplainCommand(), newVerifyCommand(), newTokenCommand())
	return root
}
