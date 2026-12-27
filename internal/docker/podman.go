package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
)

func isPodman(ctx context.Context, docker *client.Client) (bool, error) {
	v, err := docker.ServerVersion(ctx, client.ServerVersionOptions{})
	return slices.ContainsFunc(v.Components, func(c system.ComponentVersion) bool { return c.Name == "Podman Engine" }), err
}

// askPodman uses Podman's own API. Through the Docker API, Podman calls every runtime "oci", and
// lists only how capabilities differ from the defaults in containers.conf, which it does not
// reveal. Nor does it mention secrets.
func askPodman(ctx context.Context, docker *client.Client, c *container.InspectResponse) (secrets []string, _ error) {
	dial := docker.Dialer()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }}
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://podman/v4.0.0/libpod/containers/"+c.ID+"/json", http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("podman answered %s", resp.Status)
	}

	var found struct {
		BoundingCaps []string
		OCIRuntime   string
		Rootfs       string
		Config       struct {
			CreateCommand []string
			Secrets       []struct{ Name string }
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&found); err != nil {
		return nil, err
	}

	c.HostConfig.CapDrop, c.HostConfig.CapAdd = []string{"ALL"}, found.BoundingCaps
	c.HostConfig.Runtime = cmp.Or(found.OCIRuntime, "unknown")
	if found.Rootfs != "" {
		c.Mounts = append(c.Mounts, container.MountPoint{Type: mount.TypeBind, Source: found.Rootfs, Destination: "/", RW: !c.HostConfig.ReadonlyRootfs})
	}
	// Podman leaves unmasked paths out of the settings unless all of them are.
	for _, arg := range found.Config.CreateCommand {
		if _, paths, ok := strings.Cut(arg, "unmask="); ok {
			c.HostConfig.SecurityOpt = append(c.HostConfig.SecurityOpt, "unmask="+paths)
		}
	}

	for _, s := range found.Config.Secrets {
		secrets = append(secrets, s.Name)
	}
	return secrets, nil
}
