package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/moby/moby/client"
)

func newClient() (*client.Client, error) {
	opts := []client.Opt{client.FromEnv}
	if os.Getenv(client.EnvOverrideHost) == "" {
		host, err := contextHost()
		if err != nil {
			return nil, err
		}
		if host != "" {
			opts = append(opts, client.WithHost(host))
		}
	}
	return client.New(opts...)
}

func contextHost() (string, error) {
	dir := os.Getenv("DOCKER_CONFIG")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".docker")
	}

	name := os.Getenv("DOCKER_CONTEXT")
	if name == "" {
		var config struct {
			CurrentContext string `json:"currentContext"`
		}
		err := readJSON(filepath.Join(dir, "config.json"), &config)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		name = config.CurrentContext
	}

	if name == "" || name == "default" {
		return "", nil
	}

	// Docker stores each context in a directory named after the hash of its name.
	id := sha256.Sum256([]byte(name))
	var meta struct {
		Endpoints map[string]struct{ Host string }
	}
	if err := readJSON(filepath.Join(dir, "contexts", "meta", hex.EncodeToString(id[:]), "meta.json"), &meta); err != nil {
		return "", fmt.Errorf("docker context %q: %w", name, err)
	}

	host := meta.Endpoints["docker"].Host
	_, err := os.Stat(filepath.Join(dir, "contexts", "tls", hex.EncodeToString(id[:]))) //nolint:gosec // the user picks their own Docker configuration
	if err == nil || strings.HasPrefix(host, "ssh://") {
		return "", fmt.Errorf("docker context %q uses SSH or TLS, which superbox cannot read from a context: run it on that host, or set DOCKER_HOST, DOCKER_TLS_VERIFY and DOCKER_CERT_PATH", name)
	}

	return host, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path) //nolint:gosec // the user picks their own Docker configuration
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}
