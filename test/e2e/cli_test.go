//go:build e2e

package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func superbox(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var stdout, stderr strings.Builder
	cmd := exec.CommandContext(t.Context(), os.Getenv("SUPERBOX"), args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		t.Logf("superbox %s: %s", strings.Join(args, " "), stderr.String())
		return stdout.String(), exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return stdout.String(), 0
}

func xray(t *testing.T, code int, what string, args ...string) *v1alpha1.Report {
	t.Helper()
	out, got := superbox(t, append([]string{"xray", what, "--probe-image", os.Getenv("PROBE_IMAGE"), "-o", "json"}, args...)...)
	if got != code {
		t.Fatalf("exit code %d, want %d", got, code)
	}
	var r v1alpha1.Report
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return &r
}

func TestXrayPod(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	r := xray(t, 2, "pod/"+b.name, "-n", boxNamespace, "--require", "network,kernel")
	if r.Status(v1alpha1.WallNetwork) != v1alpha1.StatusProved || r.Status(v1alpha1.WallKernel) != v1alpha1.StatusBroken {
		t.Errorf("report = %+v", r.Walls)
	}
	out, code := superbox(t, "explain", "pod/"+b.name, "-n", boxNamespace)
	if code != 0 || !strings.Contains(out, "A token request would succeed.") {
		t.Errorf("explain ended with %d: %s", code, out)
	}
}

func TestVerifyEvidence(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	r, err := b.report()
	if err != nil {
		t.Fatal(err)
	}

	keys, err := clientset.CoreV1().RESTClient().Get().Namespace(systemNamespace).
		Resource("services").Name("https:superboxd:443").SubResource("proxy").Suffix("evidence-keys.pem").DoRaw(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "keys.pem")
	if err := os.WriteFile(keyFile, keys, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, tt := range map[string]struct {
		evidence string
		code     int
	}{
		"genuine": {r.Evidence, 0},
		"altered": {strings.Replace(r.Evidence, `"payload":"`, `"payload":"A`, 1), 1},
	} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(tt.evidence), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, code := superbox(t, "verify", file, "--keys", keyFile); code != tt.code {
			t.Errorf("%s: exit code %d, want %d: %s", name, code, tt.code, out)
		}
	}
}

func TestXrayContainer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		args []string
		want map[v1alpha1.Wall]v1alpha1.Status
	}{
		{"open", []string{"-e", "GITHUB_TOKEN=hunter2", "-v", "/etc:/host:ro"}, map[v1alpha1.Wall]v1alpha1.Status{
			v1alpha1.WallNetwork: v1alpha1.StatusBroken, v1alpha1.WallKernel: v1alpha1.StatusBroken,
			v1alpha1.WallFiles: v1alpha1.StatusBroken, v1alpha1.WallKeys: v1alpha1.StatusBroken,
		}},
		{"able to forge packets", []string{"--network", "none"}, map[v1alpha1.Wall]v1alpha1.Status{
			v1alpha1.WallNetwork: v1alpha1.StatusUnproved,
		}},
		{"hiding a way out behind a low TTL", []string{"--cap-drop", "ALL", "--sysctl", "net.ipv4.ip_default_ttl=1"}, map[v1alpha1.Wall]v1alpha1.Status{
			v1alpha1.WallNetwork: v1alpha1.StatusBroken,
		}},
		{"able to change its own network", []string{"--network", "none", "--cap-drop", "ALL", "--security-opt", "systempaths=unconfined"}, map[v1alpha1.Wall]v1alpha1.Status{
			v1alpha1.WallNetwork: v1alpha1.StatusUnproved,
		}},
		{"closed", []string{"--network", "none", "--cap-drop", "ALL"}, map[v1alpha1.Wall]v1alpha1.Status{
			v1alpha1.WallNetwork: v1alpha1.StatusProved, v1alpha1.WallKernel: v1alpha1.StatusBroken,
			v1alpha1.WallFiles: v1alpha1.StatusProved, v1alpha1.WallKeys: v1alpha1.StatusProved,
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := exec.CommandContext(t.Context(), "docker", append(append([]string{"run", "--detach", "--rm"}, tt.args...), os.Getenv("PROBE_IMAGE"), "hold")...).Output()
			if err != nil {
				t.Fatal(err)
			}
			id := strings.TrimSpace(string(out))
			t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", id).Run() })
			r := xray(t, 0, id)
			for wall, want := range tt.want {
				if got := r.Status(wall); got != want {
					t.Errorf("%s = %s, want %s: %+v", wall, got, want, r.Walls)
				}
			}
		})
	}

	left, err := exec.CommandContext(t.Context(), "docker", "ps", "--all", "--quiet", "--filter", "label=org.1mindlabs.superbox").Output()
	if err != nil || len(left) > 0 {
		t.Errorf("containers left behind: %s %v", left, err)
	}
}
