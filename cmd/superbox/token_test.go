package main

import (
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToken(t *testing.T) {
	var answer http.HandlerFunc
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))
	defer srv.Close()
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the identity was sent on to %s", r.Host)
	}))
	defer elsewhere.Close()

	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	identity := write("token", "me\n")
	ca := write("ca.crt", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	reply := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/token" || r.FormValue("subject_token") != "me" || r.FormValue("audience") != "prod" {
				t.Errorf("request = %s %v", r.URL, r.Form)
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}

	for _, tt := range []struct {
		name       string
		answer     http.HandlerFunc
		format     string
		want, fail string
	}{
		{"token", reply(200, `{"access_token":"abc","expires_in":300}`), "jwt", "abc\n", ""},
		{"for kubectl", reply(200, `{"access_token":"abc","expires_in":300}`), "exec-credential", `"token": "abc"`, ""},
		{"refused", reply(400, `{"error":"invalid_grant","error_description":"no"}`), "jwt", "", "refused: no (invalid_grant)"},
		{"no token in the answer", reply(200, `{}`), "jwt", "", "without a token"},
		{"another service", reply(404, `{"message":"not found"}`), "jwt", "", "404"},
		{"not JSON", reply(200, `<html>`), "jwt", "", "200"},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL, http.StatusPermanentRedirect)
		}, "jwt", "", "308"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			answer = tt.answer
			out, err := run(t, "token", "--server", srv.URL+"/", "--audience", "prod", "--identity-file", identity, "--ca-file", ca, "-o", tt.format)
			if tt.fail != "" {
				if err == nil || !strings.Contains(err.Error(), tt.fail) || out != "" {
					t.Errorf("got %q, %v; want an error with %q", out, err, tt.fail)
				}
				return
			}
			if err != nil || !strings.Contains(out, tt.want) {
				t.Errorf("got %q, %v; want %q", out, err, tt.want)
			}
		})
	}
}
