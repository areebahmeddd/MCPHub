package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/areebahmeddd/superbox/internal/evidence"
	"github.com/areebahmeddd/superbox/internal/render"
)

func newVerifyCommand() *cobra.Command {
	var (
		keyFile string
		output  *choice
	)
	cmd := &cobra.Command{
		Use:   "verify EVIDENCE --keys FILE",
		Short: "Check signed evidence without a cluster",
		Long: `Check signed evidence without a cluster.

Both signatures must hold: ECDSA P-384 and ML-DSA-87. Old evidence stays
verifiable, so its age is shown and not judged. Use "-" to read from stdin.`,
		Example: `  kubectl get boxreport my-agent -n agents -o jsonpath='{.evidence}' > evidence.json
  curl -o keys.pem https://superbox.example.com/evidence-keys.pem
  superbox verify evidence.json --keys keys.pem`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pem, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			keys, err := evidence.ParseKeys(pem)
			if err != nil {
				return fmt.Errorf("%s: %w", keyFile, err)
			}
			verifier, err := evidence.NewVerifier(keys...)
			if err != nil {
				return fmt.Errorf("%s: %w", keyFile, err)
			}

			envelope, err := readInput(cmd.InOrStdin(), args[0])
			if err != nil {
				return err
			}
			record, err := verifier.Verify(cmd.Context(), string(envelope))
			if err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			if output.String() == "json" {
				return writeJSON(w, record)
			}
			if err := render.Text(w, "pod/"+record.Pod.Name, &record.Report); err != nil {
				return err
			}
			_, err = fmt.Fprintf(w, "\nBoth signatures are valid.\nSigned by %s about pod %s/%s (%s).\nTested %s under policy %s, which requires %s.\n",
				record.Issuer, record.Pod.Namespace, record.Pod.Name, record.Pod.UID,
				record.Report.CheckedAt.UTC().Format(time.RFC3339), record.Policy.Name, joinWalls(record.Policy.Require))
			return err
		},
	}

	cmd.Flags().StringVar(&keyFile, "keys", "", "PEM file with the public keys")
	output = outputFlag(cmd, "text", "json")
	_ = cmd.MarkFlagRequired("keys")
	return cmd
}

func readInput(stdin io.Reader, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(path)
}
