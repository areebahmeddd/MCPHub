package docker

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextHost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("DOCKER_CONTEXT", "")
	write := func(path, content string) {
		t.Helper()
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want := func(host string, ok bool) {
		t.Helper()
		if got, err := contextHost(); got != host || (err == nil) != ok {
			t.Errorf("contextHost() = %q, %v; want %q", got, err, host)
		}
	}

	want("", true)
	write("config.json", `{"currentContext":"remote"}`)
	want("", false)
	// The directory is the SHA-256 of "remote".
	write("contexts/meta/b71199ebd070b36beab7317920c2c2f1d777df8d05e5527d8458fda57cb17a7a/meta.json", `{"Endpoints":{"docker":{"Host":"tcp://10.0.0.1:2376"}}}`)
	want("tcp://10.0.0.1:2376", true)
	write("contexts/tls/b71199ebd070b36beab7317920c2c2f1d777df8d05e5527d8458fda57cb17a7a/docker/ca.pem", "")
	want("", false)
	t.Setenv("DOCKER_CONTEXT", "default")
	want("", true)
}
