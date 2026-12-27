package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/docker"
	"github.com/areebahmeddd/superbox/internal/version"
)

func newXrayCommand() *cobra.Command {
	var (
		output           *choice
		image            string
		timeout          time.Duration
		require, allow   []string
		controlNamespace string
		cluster          clusterFlags
	)
	outside := box.DefaultOutside
	cmd := &cobra.Command{
		Use:   "xray CONTAINER | pod/NAME",
		Short: "Test a running container or pod now",
		Long: `Test a running container or pod now.

The test makes real connection attempts from inside the box's network and the
same attempts from outside it at the same time. A wall is only called proved
when the outside attempt got through and the one in the box did not.

For a container, superbox starts three helper containers and removes them. For
a pod, it adds an ephemeral container, which Kubernetes keeps listed until the
pod is deleted, and starts two helper pods that it removes.`,
		Example: `  superbox xray my-agent
  superbox xray pod/my-agent -n agents
  superbox xray my-agent -o svg > my-agent.svg
  superbox xray my-agent --require network,files   # exit code 2 if not proved`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			walls, err := parseWalls(require)
			if err != nil {
				return err
			}
			if len(walls) == 0 && cmd.Flags().Changed("require") {
				return errors.New("--require names no walls")
			}
			for _, name := range allow {
				if !slices.Contains(box.Checks, name) {
					return fmt.Errorf("unknown check %q in --allow: use %s", name, strings.Join(box.Checks, ", "))
				}
			}
			if err := outside.Validate(); err != nil {
				return err
			}
			if timeout <= 0 {
				return errors.New("--timeout must be longer than 0")
			}

			var report *v1alpha1.Report
			pod, ok := strings.CutPrefix(args[0], "pod/")
			if pod == "" || strings.Contains(pod, "/") {
				return fmt.Errorf("cannot test %s: name a container or pod/NAME", args[0])
			}
			if !ok && cluster != (clusterFlags{}) {
				return fmt.Errorf("%s names a container, but the flags are for a cluster: did you mean pod/%s?", args[0], args[0])
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "Testing %s...\n", args[0])
			if ok {
				report, err = xrayPod(cmd.Context(), pod, podOptions{
					cluster: cluster, controlNamespace: controlNamespace,
					image: image, timeout: timeout, outside: outside, allow: allow,
				})
			} else {
				report, err = docker.Xray(cmd.Context(), args[0], docker.Options{
					Image: image, Timeout: timeout, Outside: outside, Allow: allow,
				})
			}
			if err != nil {
				return err
			}

			if err := writeReport(cmd.OutOrStdout(), output.String(), args[0], report); err != nil {
				return err
			}
			if unmet := report.Unmet(walls); len(unmet) > 0 {
				return fmt.Errorf("%w: %s", errUnmet, joinWalls(unmet))
			}
			return nil
		},
	}

	flags := cmd.Flags()
	output = outputFlag(cmd, "text", "json", "svg")
	flags.StringSliceVar(&require, "require", nil, "walls that must be proved, or the command exits with 2")
	flags.StringSliceVar(&allow, "allow", nil, "network checks the box may pass through, such as dns-external")
	flags.DurationVar(&timeout, "timeout", 3*time.Second, "time allowed for each connection attempt")
	flags.StringVar(&image, "probe-image", version.ProbeImage(), "image of the probe")
	flags.StringVar(&controlNamespace, "control-namespace", "default", "namespace for the helper pods, without network policies of its own")
	flags.StringVar(&outside.IPv4, "outside-ipv4", outside.IPv4, "public IPv4 address serving TLS")
	flags.StringVar(&outside.IPv6, "outside-ipv6", outside.IPv6, "public IPv6 address serving TLS")
	flags.StringVar(&outside.Host, "outside-host", outside.Host, "name on the certificate of the public addresses")
	flags.StringVar(&outside.DNS, "outside-dns", outside.DNS, "public name server")
	flags.StringVar(&outside.Name, "outside-name", outside.Name, "public name to resolve")
	cluster.register(flags)
	complete(cmd, "require", wallNames(v1alpha1.Walls)...)
	complete(cmd, "allow", box.Checks...)
	return cmd
}
