package docker

import (
	"archive/tar"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func TestKernelOf(t *testing.T) {
	for runtime, want := range map[string]v1alpha1.Kernel{
		"": v1alpha1.KernelShared, "runc": v1alpha1.KernelShared, "io.containerd.runc.v2": v1alpha1.KernelShared,
		"runsc": v1alpha1.KernelGVisor, "runsc-kvm": v1alpha1.KernelGVisor, "io.containerd.kata.v2": v1alpha1.KernelVM,
		"/usr/bin/crun": v1alpha1.KernelShared, "/usr/local/bin/runsc": v1alpha1.KernelGVisor,
		"mystery": v1alpha1.KernelUnknown, "oci": v1alpha1.KernelUnknown, "crun-vm": v1alpha1.KernelUnknown,
	} {
		if got := kernelOf(&container.HostConfig{Runtime: runtime}); got != want {
			t.Errorf("runtime %q: got %s, want %s", runtime, got, want)
		}
	}
}

func TestSettings(t *testing.T) {
	escapes, doubts := settings("the container", &container.HostConfig{CapDrop: []string{"ALL"}, MaskedPaths: []string{"/proc/kcore"}}, nil)
	if len(escapes)+len(doubts) != 0 {
		t.Errorf("a locked-down container gave %v, %v", escapes, doubts)
	}
	escapes, doubts = settings("the container", &container.HostConfig{
		Privileged: true, NetworkMode: "host", PidMode: "host", IpcMode: "host", CapAdd: []string{"SYS_ADMIN"},
		SecurityOpt: []string{"seccomp=unconfined"},
		Devices:     []container.DeviceMapping{{PathOnHost: "/dev/sda"}}, DeviceCgroupRules: []string{"b *:* rmw"},
		DeviceRequests: []container.DeviceRequest{{Capabilities: [][]string{{"gpu"}}}, {Driver: "cdi", DeviceIDs: []string{"nvidia.com/gpu=all"}}},
	}, []container.MountPoint{{Type: mount.TypeBind, Source: "/var/run/docker.sock"}, {Type: mount.TypeBind, Source: "/home/me"}})
	if len(escapes) != 10 || len(doubts) != 5 {
		t.Errorf("escapes = %v, doubts = %v", escapes, doubts)
	}
	for _, host := range []container.HostConfig{
		{MaskedPaths: []string{}},
		{MaskedPaths: []string{"/proc/kcore"}, ReadonlyPaths: []string{}},
		{MaskedPaths: []string{"/proc/kcore"}, ReadonlyPaths: []string{"/proc/bus"}},
		{SecurityOpt: []string{"unmask=ALL"}},
	} {
		host.CapDrop = []string{"ALL"}
		if escapes, doubts = settings("the container", &host, nil); len(escapes) != 1 || len(doubts) != 1 {
			t.Errorf("%+v gave %v, %v", host, escapes, doubts)
		}
	}
}

func TestFilesAndKeys(t *testing.T) {
	files := filesWall(&container.HostConfig{}, []container.MountPoint{
		{Type: mount.TypeVolume, Source: "/var/lib/docker/volumes/x"},
		{Type: mount.TypeBind, Source: "/home/me", Destination: "/work", RW: true},
		{Type: mount.TypeBind, Source: "/etc", Destination: "/host"},
	})
	if files.Status != v1alpha1.StatusBroken || len(files.Reasons) != 2 ||
		!strings.Contains(files.Reasons[0], "writable") || !strings.Contains(files.Reasons[1], "read-only") {
		t.Errorf("files = %+v", files)
	}
	if got := filesWall(&container.HostConfig{Privileged: true}, nil); got.Status != v1alpha1.StatusBroken {
		t.Errorf("files of a privileged container = %+v", got)
	}
	for _, host := range []container.HostConfig{
		{Devices: []container.DeviceMapping{{PathOnHost: "/dev/sda"}}},
		{DeviceCgroupRules: []string{"b *:* rmw"}},
		{DeviceRequests: []container.DeviceRequest{{Driver: "cdi", DeviceIDs: []string{"vendor.com/disk=sda"}}}},
	} {
		if got := filesWall(&host, nil); got.Status != v1alpha1.StatusUnproved || len(got.Reasons) != 1 {
			t.Errorf("files with a device of the host = %+v", got)
		}
	}
	keys := keysWall(&container.Config{Env: []string{"PATH=/bin", "GITHUB_TOKEN=hunter2", "EMPTY_TOKEN="}}, nil, nil)
	if keys.Status != v1alpha1.StatusBroken || len(keys.Reasons) != 1 || strings.Contains(keys.Reasons[0], "hunter2") {
		t.Errorf("keys = %+v", keys)
	}
}

func TestSecretsOfDocker(t *testing.T) {
	for _, path := range []string{"/run/secrets", "/run/secrets/db"} {
		if got := keysWall(&container.Config{}, []container.MountPoint{{Destination: path}}, nil); got.Status != v1alpha1.StatusBroken {
			t.Errorf("mount at %s: %+v", path, got)
		}
	}
	if got := keysWall(&container.Config{}, nil, []string{"db"}); got.Status != v1alpha1.StatusBroken {
		t.Errorf("Podman secret: %+v", got)
	}
	if got := keysWall(&container.Config{Env: []string{"DB=*******"}}, nil, nil); got.Status != v1alpha1.StatusBroken {
		t.Errorf("Podman secret in the environment: %+v", got)
	}
	if got := keysWall(&container.Config{Labels: map[string]string{"com.docker.swarm.task.id": "t"}}, nil, nil); got.Status != v1alpha1.StatusUnproved {
		t.Errorf("Swarm service: %+v", got)
	}
}

func TestOnHost(t *testing.T) {
	for _, tt := range []struct {
		kind, flags, device string
		want                bool
	}{
		{"none", "bind", "/etc", true},
		{"none", "ro,rbind", "//etc", true},
		{"tmpfs", "bind", "/etc", true}, // the kernel ignores the type
		{"ext4", "", "/dev/sda1", true},
		{"overlay", "lowerdir=/etc:/usr", "overlay", true},
		{"tmpfs", "size=1m", "tmpfs", false},
		{"nfs", "addr=192.0.2.1", ":/exports", false},
		{"cifs", "addr=192.0.2.1", "//server/share", false},
		{"", "", "", false},
	} {
		if got := onHost(map[string]string{"type": tt.kind, "o": tt.flags, "device": tt.device}); got != tt.want {
			t.Errorf("onHost(%+v) = %v", tt, got)
		}
	}
}

func TestResolvers(t *testing.T) {
	networks := &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{"n": {Gateway: netip.MustParseAddr("10.89.0.1")}}}
	got := resolvers("example.com", []container.InspectResponse{{
		HostConfig: &container.HostConfig{DNS: []netip.Addr{netip.MustParseAddr("192.0.2.53")}}, NetworkSettings: networks,
	}})
	want := []string{"10.89.0.1:53", "127.0.0.11:53", "192.0.2.53:53"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].Address != want[i] || got[i].Name != "dns-external" {
			t.Errorf("got %+v, want %s", got[i], want[i])
		}
	}
}

func TestNeighbors(t *testing.T) {
	type host struct {
		NetworkMode, PidMode string
		CapAdd, CapDrop      []string
	}
	none, admin := []string{"ALL"}, []string{"NET_ADMIN"}
	containers := map[string]struct {
		state container.ContainerState
		host  host
	}{
		"root":     {container.StateRunning, host{NetworkMode: "none"}}, // has NET_RAW
		"middle":   {container.StateRunning, host{NetworkMode: "container:root", CapDrop: none}},
		"leaf":     {container.StateRunning, host{NetworkMode: "container:middle", CapDrop: none}},
		"firewall": {container.StateExited, host{NetworkMode: "container:other", CapAdd: admin}},
		"harmless": {container.StateExited, host{NetworkMode: "container:other", CapAdd: []string{"NET_RAW"}, CapDrop: none}},
		"unused":   {container.StateCreated, host{NetworkMode: "container:other", CapAdd: admin}},
		"other":    {container.StateRunning, host{NetworkMode: "bridge", CapDrop: none}},
		"debugger": {container.StateRunning, host{NetworkMode: "container:watched", PidMode: "container:init", CapDrop: none}},
		"init":     {container.StateRunning, host{NetworkMode: "bridge", PidMode: "host", CapDrop: none}},
		"watched":  {container.StateRunning, host{NetworkMode: "bridge", CapDrop: none}},
		"old":      {container.StateExited, host{NetworkMode: "container:removed", CapAdd: admin}},
		"orphan":   {container.StateRunning, host{NetworkMode: "container:removed", CapDrop: none}},
		"by path":  {container.StateRunning, host{NetworkMode: "ns:/run/netns/x", CapDrop: none}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{version}/containers/json", func(w http.ResponseWriter, r *http.Request) {
		var list []map[string]any
		for _, id := range slices.Sorted(maps.Keys(containers)) {
			if state := containers[id].state; state == container.StateRunning || r.URL.Query().Get("all") != "" {
				list = append(list, map[string]any{"Id": id, "State": state, "HostConfig": host{NetworkMode: "host"}}) // as Podman 5 does
			}
		}
		_ = json.NewEncoder(w).Encode(list)
	})
	mux.HandleFunc("GET /{version}/containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		c, ok := containers[r.PathValue("id")]
		if !ok {
			http.Error(w, "{}", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": r.PathValue("id"), "Name": "/" + r.PathValue("id"), "HostConfig": c.host})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	docker, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")), client.WithAPIVersion("1.50"))
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()

	const unknown = "it is not known who else is in the container's network"
	unsure := []string{"by path", "orphan"} // could be in any network
	for id, want := range map[string]struct {
		neighbors []string
		doubts    []string
	}{
		"root":    {[]string{"leaf", "middle"}, nil},
		"leaf":    {[]string{"middle", "root"}, []string{"root, which shares the network, can forge network packets: drop the NET_RAW capability"}},
		"other":   {nil, []string{"firewall, which shared the network, can change its own network (NET_ADMIN)"}},
		"watched": {[]string{"debugger"}, []string{"debugger, which shares the network, sees the probe's process and could tamper with it"}},
		"orphan":  {nil, []string{unknown}},
		"by path": {nil, []string{unknown}},
	} {
		mode := container.NetworkMode(containers[id].host.NetworkMode)
		found, doubts, err := xray{docker: docker}.neighbors(t.Context(), container.InspectResponse{ID: id, HostConfig: &container.HostConfig{NetworkMode: mode}})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, n := range found {
			if !slices.Contains(unsure, n.ID) {
				ids = append(ids, n.ID)
			}
		}
		if !slices.Equal(ids, want.neighbors) || !slices.Equal(doubts, want.doubts) {
			t.Errorf("%s: found %v, doubts %q", id, ids, doubts)
		}
	}
}

func TestCopiedSecret(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{version}/containers/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "none" || r.URL.Query().Get("path") != "/run/secrets" {
			http.Error(w, "{}", http.StatusNotFound)
			return
		}
		w.Header().Set("X-Docker-Container-Path-Stat", "e30=")
		archive := tar.NewWriter(w)
		_ = archive.WriteHeader(&tar.Header{Name: "secrets/", Typeflag: tar.TypeDir})
		if r.PathValue("id") == "copied" {
			_ = archive.WriteHeader(&tar.Header{Name: "secrets/db", Typeflag: tar.TypeReg, Size: 7})
			_, _ = archive.Write([]byte("hunter2"))
		}
		_ = archive.Close()
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	docker, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(server.URL, "http://")), client.WithAPIVersion("1.50"))
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	for id, want := range map[string]string{"none": "", "empty": "", "copied": "db"} {
		if got, err := (xray{docker: docker}).copiedSecret(t.Context(), id); err != nil || got != want {
			t.Errorf("%s: got %q, %v", id, got, err)
		}
	}
}
