package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/kube"
	"github.com/areebahmeddd/superbox/internal/render"
)

func newExplainCommand() *cobra.Command {
	var (
		output  *choice
		cluster clusterFlags
	)
	cmd := &cobra.Command{
		Use:   "explain pod/NAME",
		Short: "Show the latest report on a pod and what its policy makes of it",
		Long: `Show the latest report on a pod and what its policy makes of it.

This reads the BoxReport as it is shown to people. superboxd decides from the
signed evidence inside it, which "superbox verify" can check.`,
		Example: `  superbox explain pod/my-agent -n agents
  superbox explain pod/my-agent -n agents -o svg > my-agent.svg`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimPrefix(args[0], "pod/")
			if name == "" || strings.Contains(name, "/") {
				return fmt.Errorf("cannot explain %s: name a pod with pod/NAME", args[0])
			}
			config, namespace, err := cluster.load()
			if err != nil {
				return err
			}
			scheme := runtime.NewScheme()
			if err := errors.Join(clientgoscheme.AddToScheme(scheme), v1alpha1.AddToScheme(scheme)); err != nil {
				return err
			}
			c, err := client.New(config, client.Options{Scheme: scheme})
			if err != nil {
				return err
			}
			return explain(cmd.Context(), cmd.OutOrStdout(), c, client.ObjectKey{Namespace: namespace, Name: name}, output.String())
		},
	}

	output = outputFlag(cmd, "text", "json", "svg")
	cluster.register(cmd.Flags())
	return cmd
}

func explain(ctx context.Context, w io.Writer, c client.Reader, key client.ObjectKey, output string) error {
	var pod corev1.Pod
	if err := c.Get(ctx, key, &pod); err != nil {
		return err
	}

	policy, err := kube.PolicyFor(ctx, c, &pod)
	if meta.IsNoMatchError(err) {
		return errors.New(`superbox is not installed in this cluster: "superbox xray" works without it`)
	}
	if err != nil {
		return err
	}

	var stored v1alpha1.BoxReport
	if err := c.Get(ctx, key, &stored); apierrors.IsNotFound(err) {
		state := "superboxd has not seen it"
		if c := kube.Condition(&pod); c != nil {
			state = render.Clean(c.Message)
		}
		return fmt.Errorf("pod %s has not been tested yet: %s", key.Name, state)
	} else if err != nil {
		return err
	}

	if err := writeReport(w, output, "pod/"+key.Name, &stored.Report); err != nil || output != "text" {
		return err
	}

	revision, err := kube.CurrentRevision(ctx, c, &pod, policy)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(w, "\nPolicy %s requires %s and is in %s mode.\nTested %s ago. %s\n",
		policy.Name, joinWalls(policy.Spec.Require), policy.Spec.Mode,
		time.Since(stored.Report.CheckedAt.Time).Round(time.Second), outcome(policy, &stored, revision))
	return err
}

func outcome(policy *v1alpha1.BoxPolicy, stored *v1alpha1.BoxReport, revision string) string {
	if len(policy.Spec.Audiences) == 0 {
		return "The policy lists no audiences, so no token can be requested."
	}
	report := &stored.Report
	var problem string
	switch unmet := report.Unmet(policy.Spec.Require); {
	case report.Revision != revision:
		problem = "the box has changed since the test"
	case time.Now().After(stored.ExpiresAt.Time):
		problem = "the test is too old"
	case len(unmet) > 0:
		problem = joinWalls(unmet) + " not proved"
	default:
		return "A token request would succeed."
	}
	if policy.Spec.Mode == v1alpha1.ModeEnforce {
		return "A token request would be refused: " + problem + "."
	}
	return "A token request would succeed, but Enforce mode would refuse it: " + problem + "."
}
