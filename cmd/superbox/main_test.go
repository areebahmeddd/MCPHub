package main

import (
	"io"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	cmd := newRootCommand()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestBadArguments(t *testing.T) {
	for _, tt := range []struct{ args, want string }{
		{"xray", "accepts 1 arg"},
		{"xray a b", "accepts 1 arg"},
		{"xray a -o yaml", `invalid argument "yaml" for "-o, --output"`},
		{"xray a --require network,roof", `unknown wall "roof"`},
		{"xray a --require=", "names no walls"},
		{"xray a --allow internet", `unknown check "internet"`},
		{"xray a --timeout 0s", "--timeout"},
		{"xray a --outside-ipv4= --outside-ipv6=", "outside IPv4 or IPv6"},
		{"xray a -n agents", "did you mean pod/a?"},
		{"xray deployment/a", "name a container or pod/NAME"},
		{"xray pod/", "name a container or pod/NAME"},
		{"xray deployment/a -n agents", "name a container or pod/NAME"},
		{"explain deployment/a", "name a pod with pod/NAME"},
		{"explain pod/", "name a pod with pod/NAME"},
		{"explain a -o yaml", `invalid argument "yaml" for "-o, --output"`},
		{"verify e", `required flag(s) "keys"`},
		{"verify e --keys no-such-file", "no-such-file"},
		{"token --audience a", `required flag(s) "server"`},
		{"token --audience a --server http://x", "https"},
		{"token --audience a --server https://x -o yaml", `invalid argument "yaml" for "-o, --output"`},
		{"token --audience a --server https://x --identity-file no-such-file", "no service account token for superbox"},
		{"prove a", "unknown command"},
	} {
		if _, err := run(t, strings.Fields(tt.args)...); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("superbox %s: got %v, want %q", tt.args, err, tt.want)
		}
	}
}

func TestSuggestionIsReadable(t *testing.T) {
	_, err := run(t, "xry")
	if got := cleanLines(err); !strings.Contains(got, "\n  xray\n") {
		t.Errorf("got %q", got)
	}
}
