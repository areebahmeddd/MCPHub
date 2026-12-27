package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientauthentication "k8s.io/client-go/pkg/apis/clientauthentication/v1"
)

type tokenOptions struct{ server, audience, identityFile, caFile string }

func newTokenCommand() *cobra.Command {
	var (
		o      tokenOptions
		output *choice
	)
	cmd := &cobra.Command{
		Use:   "token --server URL --audience NAME",
		Short: "Get a token for a resource, from inside a box",
		Long: `Get a token for a resource, from inside a box.

The box proves who it is with a service account token that Kubernetes mounts
for superbox. With -o exec-credential the command works as a kubectl plugin.`,
		Example: `  superbox token --server https://superboxd.superbox-system.svc --audience openbao`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			token, expires, err := requestToken(cmd.Context(), o)
			if err != nil {
				return err
			}
			if output.String() == "jwt" {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), token)
				return err
			}
			return writeJSON(cmd.OutOrStdout(), clientauthentication.ExecCredential{
				APIVersion: clientauthentication.SchemeGroupVersion.String(), Kind: "ExecCredential",
				Status: &clientauthentication.ExecCredentialStatus{Token: token, ExpirationTimestamp: &metav1.Time{Time: expires}},
			})
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&o.server, "server", "", "URL of superboxd")
	flags.StringVar(&o.audience, "audience", "", "resource the token is for")
	flags.StringVar(&o.identityFile, "identity-file", "/var/run/secrets/superbox/token", "service account token issued for superbox")
	flags.StringVar(&o.caFile, "ca-file", "", "PEM certificates to trust for the server, instead of the system ones")
	output = outputFlag(cmd, "jwt", "exec-credential")
	_ = cmd.MarkFlagRequired("server")
	_ = cmd.MarkFlagRequired("audience")
	return cmd
}

func requestToken(ctx context.Context, o tokenOptions) (token string, expires time.Time, err error) {
	if !strings.HasPrefix(o.server, "https://") {
		return "", time.Time{}, errors.New("server must be an https URL")
	}

	identity, err := os.ReadFile(o.identityFile)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("no service account token for superbox: %w", err)
	}

	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if o.caFile != "" {
		pem, err := os.ReadFile(o.caFile)
		if err != nil {
			return "", time.Time{}, err
		}
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(pem) {
			return "", time.Time{}, fmt.Errorf("%s holds no certificates", o.caFile)
		}
	}

	form := url.Values{
		"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"},
		"subject_token":      {strings.TrimSpace(string(identity))},
		"audience":           {o.audience},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(o.server, "/")+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsConfig, Proxy: http.ProxyFromEnvironment},
		// The identity goes to the server that was named and to no other.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	defer resp.Body.Close()

	var body struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", time.Time{}, fmt.Errorf("server answered %s: %w", resp.Status, err)
	}

	switch {
	case body.Error != "":
		return "", time.Time{}, fmt.Errorf("refused: %s (%s)", body.Description, body.Error)
	case resp.StatusCode != http.StatusOK || body.AccessToken == "":
		return "", time.Time{}, fmt.Errorf("server answered %s without a token: is %s the address of superboxd?", resp.Status, o.server)
	}

	return body.AccessToken, started.Add(time.Duration(body.ExpiresIn) * time.Second), nil
}
