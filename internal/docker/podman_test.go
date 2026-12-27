package docker

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func TestAskPodman(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v4.0.0/libpod/containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "closed":
			_, _ = w.Write([]byte(`{"BoundingCaps":null}`))
		case "raw":
			_, _ = w.Write([]byte(`{"BoundingCaps":["CAP_CHOWN","CAP_NET_RAW"],"OCIRuntime":"runsc","Rootfs":"/srv/box",
				"Config":{"Secrets":[{"Name":"db"}],"CreateCommand":["podman","run","--security-opt=unmask=/proc/sys","x"]}}`))
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	docker, err := client.New(client.WithHost("tcp://" + strings.TrimPrefix(server.URL, "http://")))
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()

	inspected := func(id string) *container.InspectResponse {
		return &container.InspectResponse{ID: id, HostConfig: &container.HostConfig{}, Config: &container.Config{}}
	}

	closed := inspected("closed")
	secrets, err := askPodman(t.Context(), docker, closed)
	if err != nil || len(secrets) != 0 || len(closed.HostConfig.CapAdd) != 0 || len(closed.Mounts) != 0 ||
		unmasked(closed.HostConfig) || kernelOf(closed.HostConfig) != v1alpha1.KernelUnknown {
		t.Errorf("closed: %+v, %v, %v", closed, secrets, err)
	}

	raw := inspected("raw")
	secrets, err = askPodman(t.Context(), docker, raw)
	if err != nil || !slices.Equal(secrets, []string{"db"}) || !slices.Contains(raw.HostConfig.CapAdd, "CAP_NET_RAW") ||
		!unmasked(raw.HostConfig) || kernelOf(raw.HostConfig) != v1alpha1.KernelGVisor ||
		filesWall(raw.HostConfig, raw.Mounts).Status != v1alpha1.StatusBroken {
		t.Errorf("raw: %+v, %v, %v", raw, secrets, err)
	}

	if _, err := askPodman(t.Context(), docker, inspected("gone")); err == nil {
		t.Error("a missing answer passed for a container without capabilities")
	}
}
