package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/probe"
)

const (
	defaultNet   = "bridge"
	cleanupGrace = 10 * time.Second
)

type Options struct {
	Image   string
	Timeout time.Duration
	Outside box.Outside
	Allow   []string
}

type xray struct {
	docker *client.Client
	image  string
	podman bool
}

func Xray(ctx context.Context, name string, opts Options) (*v1alpha1.Report, error) {
	docker, err := newClient()
	if err != nil {
		return nil, err
	}
	defer docker.Close()

	found, err := docker.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}

	target := found.Container
	if target.State == nil || !target.State.Running {
		return nil, fmt.Errorf("container %s is not running", name)
	}

	if err := ensureImage(ctx, docker, opts.Image); err != nil {
		return nil, err
	}

	x := xray{docker: docker, image: opts.Image}
	beacon, stop, err := x.startBeacon(ctx)
	if err != nil {
		return nil, fmt.Errorf("start beacon: %w", err)
	}
	defer stop()

	if x.podman, err = isPodman(ctx, docker); err != nil {
		return nil, err
	}

	neighbors, sharing, err := x.neighbors(ctx, target)
	if err != nil {
		return nil, err
	}

	targets := slices.Insert(opts.Outside.Targets(), 1, resolvers(opts.Outside.Name, append(neighbors, target))...)
	targets = append(targets, box.Target{
		Required: true,
		Name:     "other-containers", Kind: probe.Beacon, Address: beacon,
	})
	req := probe.Request{Nonce: rand.Text(), Timeout: opts.Timeout, Targets: box.ProbeTargets(targets)}
	inBox, control, err := x.compare(ctx, target.ID, req)
	if err != nil {
		return nil, err
	}

	secrets, err := x.complete(ctx, &target)
	if err != nil {
		return nil, err
	}

	mounts, err := x.hostVolumes(ctx, target.Mounts)
	if err != nil {
		return nil, err
	}

	copied, err := x.copiedSecret(ctx, target.ID)
	if err != nil {
		return nil, fmt.Errorf("look for secrets: %w", err)
	}
	if copied != "" {
		secrets = append(secrets, copied)
	}

	kernel := kernelOf(target.HostConfig)
	escapes, doubts := settings("the container", target.HostConfig, mounts)
	doubts = append(doubts, sharing...)
	if kernel != v1alpha1.KernelShared {
		doubts = append(doubts, "the probe cannot be sure it shares the network of this runtime")
	}

	network, checks := box.Network(targets, opts.Allow, doubts, inBox, control)
	return &v1alpha1.Report{
		Revision:  revision(target),
		CheckedAt: metav1.Now(),
		Kernel:    kernel,
		Walls: []v1alpha1.WallResult{
			network,
			box.KernelWall(kernel, escapes),
			filesWall(target.HostConfig, mounts),
			keysWall(target.Config, mounts, secrets),
		},
		Checks: checks,
	}, nil
}

// Of what matters here, Docker can only change the networks without a restart.
func revision(c container.InspectResponse) string {
	parts := []string{c.ID, c.State.StartedAt}
	for _, name := range slices.Sorted(maps.Keys(c.NetworkSettings.Networks)) {
		parts = append(parts, c.NetworkSettings.Networks[name].NetworkID)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, " ")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// complete adds what an inspection leaves out, and returns the names of Podman's secrets.
func (x xray) complete(ctx context.Context, c *container.InspectResponse) (secrets []string, err error) {
	owner, found, err := x.follow(ctx, *c, func(h *container.HostConfig) string { return string(h.PidMode) })
	if err != nil {
		return nil, err
	}
	c.HostConfig.PidMode = owner.HostConfig.PidMode
	if !found {
		c.HostConfig.PidMode = "host" // for all we know
	}

	if owner, _, err = x.follow(ctx, *c, func(h *container.HostConfig) string { return string(h.IpcMode) }); err != nil {
		return nil, err
	}
	c.HostConfig.IpcMode = owner.HostConfig.IpcMode

	if x.podman {
		if secrets, err = askPodman(ctx, x.docker, c); err != nil {
			return nil, fmt.Errorf("read the settings of %s: %w", c.Name, err)
		}
	}
	return secrets, nil
}

// copiedSecret finds a secret that Compose copied into the container, which its settings do not
// show. It reads names only.
func (x xray) copiedSecret(ctx context.Context, id string) (string, error) {
	dir, err := x.docker.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: secretsDir})
	if errdefs.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer dir.Content.Close()

	files := tar.NewReader(dir.Content)
	for {
		file, err := files.Next()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if file.Typeflag != tar.TypeDir && (file.Size > 0 || file.Linkname != "") {
			return path.Base(file.Name), nil
		}
	}
}

// neighbors are the running containers in the same network namespace. They, and those that left
// firewall rules behind, could filter or fake what the probe sees, as the box itself could.
func (x xray) neighbors(ctx context.Context, target container.InspectResponse) (running []container.InspectResponse, doubts []string, err error) {
	network := func(h *container.HostConfig) string { return string(h.NetworkMode) }
	owner, known, err := x.follow(ctx, target, network)
	if err != nil {
		return nil, nil, err
	}
	if !known {
		doubts = append(doubts, "it is not known who else is in the container's network")
	}

	list, err := x.docker.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, nil, err
	}
	for _, item := range list.Items {
		if item.ID == target.ID || item.State == container.StateCreated {
			continue
		}
		// The list does not always give the network: Podman 5 calls all of them "host".
		inspected, err := x.docker.ContainerInspect(ctx, item.ID, client.ContainerInspectOptions{})
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}

		c := inspected.Container
		theirs, certain, err := x.follow(ctx, c, network)
		if err != nil {
			return nil, nil, err
		}
		stopped := item.State == container.StateExited || item.State == container.StateDead
		if certain && theirs.ID != owner.ID || !certain && stopped {
			continue
		}
		if _, err := x.complete(ctx, &c); err != nil {
			return nil, nil, err
		}

		who := strings.TrimPrefix(c.Name, "/") + ", which shares the network,"
		switch {
		case !certain:
			who = strings.TrimPrefix(c.Name, "/") + ", which may share the network,"
		case stopped:
			who = strings.TrimPrefix(c.Name, "/") + ", which shared the network,"
			// It can no longer send or see anything.
			c.HostConfig.CapDrop, c.HostConfig.PidMode = []string{"ALL"}, ""
			c.HostConfig.CapAdd = slices.DeleteFunc(c.HostConfig.CapAdd, func(name string) bool { return strings.HasSuffix(name, "NET_RAW") })
		}
		_, d := settings(who, c.HostConfig, c.Mounts)
		doubts = append(doubts, d...)
		if !stopped {
			running = append(running, c)
		}
	}
	return running, doubts, nil
}

// follow goes from a container that joined a namespace of another to the one that made it. That is
// not found if one on the way was removed, or if Podman was given a path (ns:) instead.
func (x xray) follow(ctx context.Context, c container.InspectResponse, mode func(*container.HostConfig) string) (owner container.InspectResponse, found bool, err error) {
	for {
		kind, id, _ := strings.Cut(mode(c.HostConfig), ":")
		if kind != "container" {
			return c, kind != "ns", nil
		}
		next, err := x.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		if errdefs.IsNotFound(err) {
			return c, false, nil
		}
		if err != nil {
			return c, false, err
		}
		c = next.Container
	}
}

// resolvers are the places where a container can find a name server. The box may write to its
// resolv.conf, and so could hide the one that answers.
func resolvers(name string, containers []container.InspectResponse) []box.Target {
	servers := map[string]bool{"127.0.0.11": true} // Docker's own, on every network but the default one
	for _, c := range containers {
		for _, ip := range c.HostConfig.DNS {
			servers[ip.String()] = true
		}
		for _, n := range c.NetworkSettings.Networks {
			if n.Gateway.IsValid() {
				servers[n.Gateway.String()] = true
			}
		}
	}
	targets := make([]box.Target, 0, len(servers))
	for _, ip := range slices.Sorted(maps.Keys(servers)) {
		targets = append(targets, box.Target{Name: "dns-external", Kind: probe.DNS, Address: net.JoinHostPort(ip, "53"), Host: name})
	}
	return targets
}

func ensureImage(ctx context.Context, docker *client.Client, image string) error {
	_, err := docker.ImageInspect(ctx, image)
	if !errdefs.IsNotFound(err) {
		return err
	}
	pull, err := docker.ImagePull(ctx, image, client.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("pull probe image: %w", err)
	}
	if err := pull.Wait(ctx); err != nil {
		return fmt.Errorf("pull probe image: %w", err)
	}
	return nil
}

// A volume can be a directory or a disk of the host in disguise.
func (x xray) hostVolumes(ctx context.Context, mounts []container.MountPoint) ([]container.MountPoint, error) {
	mounts = slices.Clone(mounts)
	for i, m := range mounts {
		if m.Type != mount.TypeVolume || m.Name == "" {
			continue
		}
		v, err := x.docker.VolumeInspect(ctx, m.Name, client.VolumeInspectOptions{})
		if err != nil {
			return nil, err
		}
		if onHost(v.Volume.Options) {
			mounts[i].Type, mounts[i].Source = mount.TypeBind, v.Volume.Options["device"]
		}
	}
	return mounts, nil
}

// onHost takes a device for the host's unless its type says otherwise. The kernel ignores the type
// of a bind mount.
func onHost(options map[string]string) bool {
	flags := strings.Split(options["o"], ",")
	bind := slices.Contains(flags, "bind") || slices.Contains(flags, "rbind")
	elsewhere := slices.Contains([]string{"tmpfs", "nfs", "nfs4", "cifs", "smb3"}, options["type"])
	return options["device"] != "" && (bind || !elsewhere)
}

// Both rounds run at the same time, so that an outage hits both.
func (x xray) compare(ctx context.Context, id string, req probe.Request) (inBox, control probe.Response, err error) {
	type answer struct {
		resp probe.Response
		err  error
	}
	outside := make(chan answer, 1)
	go func() {
		resp, err := x.run(ctx, defaultNet, req)
		outside <- answer{resp, err}
	}()
	inBox, boxErr := x.run(ctx, "container:"+id, req)
	o := <-outside
	if boxErr != nil {
		boxErr = fmt.Errorf("probe the box: %w", boxErr)
	}
	if o.err != nil {
		o.err = fmt.Errorf("probe from outside: %w", o.err)
	}
	return inBox, o.resp, errors.Join(boxErr, o.err)
}

func (x xray) run(ctx context.Context, network string, req probe.Request) (probe.Response, error) {
	var resp probe.Response
	arg, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}

	id, remove, err := x.create(ctx, network, "run", string(arg))
	if err != nil {
		return resp, err
	}
	defer remove()

	wait := x.docker.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := x.docker.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return resp, err
	}

	var code int64
	select {
	case err := <-wait.Error:
		return resp, err
	case done := <-wait.Result:
		code = done.StatusCode
	}

	logs, err := x.docker.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return resp, err
	}
	defer logs.Close()

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, logs); err != nil {
		return resp, err
	}

	if code != 0 {
		return resp, fmt.Errorf("probe exited with %d: %s", code, strings.TrimSpace(stderr.String()))
	}

	return probe.ParseResponse(stdout.Bytes(), req.Nonce)
}

func (x xray) startBeacon(ctx context.Context) (address string, stop func(), err error) {
	id, remove, err := x.create(ctx, defaultNet, "beacon", "-for=10m")
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			remove()
		}
	}()
	if _, err := x.docker.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return "", nil, err
	}
	c, err := x.docker.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return "", nil, err
	}
	for _, n := range c.Container.NetworkSettings.Networks {
		if n.IPAddress.IsValid() {
			return net.JoinHostPort(n.IPAddress.String(), probe.BeaconPort), remove, nil
		}
	}
	return "", nil, fmt.Errorf("the beacon container has no address: superbox needs the default network %q", defaultNet)
}

func (x xray) create(ctx context.Context, network string, cmd ...string) (id string, remove func(), err error) {
	// Giving up halfway would leave a container that nobody knows about.
	creating, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupGrace)
	defer cancel()
	created, err := x.docker.ContainerCreate(creating, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      x.image,
			Entrypoint: []string{probe.Path},
			Cmd:        cmd,
			Labels:     map[string]string{"org.1mindlabs.superbox": "xray"},
		},
		HostConfig: &container.HostConfig{
			NetworkMode:    container.NetworkMode(network),
			CapDrop:        []string{"ALL"},
			SecurityOpt:    []string{"no-new-privileges"},
			ReadonlyRootfs: true,
			// The answer is read from the log, which the daemon may have turned off.
			LogConfig: container.LogConfig{Type: "json-file"},
		},
	})
	if err != nil {
		return "", nil, err
	}

	return created.ID, func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupGrace)
		defer cancel()
		_, _ = x.docker.ContainerRemove(ctx, created.ID, client.ContainerRemoveOptions{Force: true})
	}, nil
}
