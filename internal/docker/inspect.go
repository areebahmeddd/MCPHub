package docker

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
)

// The probe runs beside the container under the default runtime, so it cannot see the kernel for
// itself.
func kernelOf(host *container.HostConfig) v1alpha1.Kernel {
	name := path.Base(strings.ToLower(host.Runtime))
	switch {
	case strings.Contains(name, "runsc"), strings.Contains(name, "gvisor"):
		return v1alpha1.KernelGVisor
	case strings.Contains(name, "kata"):
		return v1alpha1.KernelVM
	case host.Runtime == "", slices.Contains(sharedRuntimes, name):
		return v1alpha1.KernelShared
	default:
		return v1alpha1.KernelUnknown
	}
}

// Similar names, such as crun-vm, can mean something else.
var sharedRuntimes = []string{"runc", "io.containerd.runc.v2", "crun", "nvidia"}

func settings(who string, host *container.HostConfig, mounts []container.MountPoint) (escapes, doubts []string) {
	escapes, doubts = box.Capabilities(who, host.CapAdd, host.CapDrop)
	switch {
	case host.Privileged:
		escapes = append(escapes, who+" is privileged")
		doubts = append(doubts, who+" is privileged and can change its own network")
	case unmasked(host):
		escapes = append(escapes, who+" sees an unmasked /proc")
		doubts = append(doubts, who+" sees an unmasked /proc and can change its own network")
	}

	if host.NetworkMode == "host" { // IsHost is always false in a Windows build
		escapes = append(escapes, "uses the host's network")
	}

	if host.PidMode.IsHost() {
		escapes = append(escapes, "shares the host's process list")
		doubts = append(doubts, who+" sees the probe's process and could tamper with it")
	}

	if host.IpcMode.IsHost() {
		escapes = append(escapes, "shares the host's memory segments")
	}

	for _, opt := range host.SecurityOpt {
		if strings.HasSuffix(opt, "unconfined") {
			escapes = append(escapes, "runs with "+opt)
		}
	}

	for _, d := range host.Devices {
		escapes = append(escapes, "can use host device "+d.PathOnHost)
	}

	for _, d := range host.DeviceRequests { // --gpus and CDI
		escapes = append(escapes, "can use host devices ("+requested(d)+")")
	}

	if len(host.DeviceCgroupRules) > 0 {
		escapes = append(escapes, "can use host devices ("+strings.Join(host.DeviceCgroupRules, ", ")+")")
	}

	for _, m := range mounts {
		if m.Type == mount.TypeBind && strings.HasSuffix(m.Source, ".sock") {
			doubts = append(doubts, fmt.Sprintf("%s can use the host's %s, perhaps to start a container without walls", who, m.Source))
		}
	}

	return escapes, doubts
}

func requested(d container.DeviceRequest) string {
	return strings.Join(append(slices.Concat(d.Capabilities...), d.DeviceIDs...), ", ")
}

// Docker turns systempaths=unconfined into empty lists, and its API takes lists of its own.
func unmasked(host *container.HostConfig) bool {
	return host.MaskedPaths != nil && len(host.MaskedPaths) == 0 ||
		host.ReadonlyPaths != nil && !slices.Contains(host.ReadonlyPaths, "/proc/sys") ||
		slices.ContainsFunc(host.SecurityOpt, func(opt string) bool { return strings.HasPrefix(opt, "unmask=") })
}

func filesWall(host *container.HostConfig, mounts []container.MountPoint) v1alpha1.WallResult {
	var broken, unproved []string
	if host.Privileged {
		broken = append(broken, "the container is privileged and can mount the host's disks")
	}
	// Docker does not say which devices are disks.
	for _, d := range host.Devices {
		unproved = append(unproved, "host device "+d.PathOnHost+" may be a disk")
	}
	for _, d := range host.DeviceRequests {
		unproved = append(unproved, "host devices ("+requested(d)+") may be disks")
	}
	if len(host.DeviceCgroupRules) > 0 {
		unproved = append(unproved, "host devices ("+strings.Join(host.DeviceCgroupRules, ", ")+") may be disks")
	}
	for _, m := range mounts {
		if m.Type != mount.TypeBind {
			continue
		}
		access := "read-only"
		if m.RW {
			access = "writable"
		}
		if strings.HasSuffix(m.Source, ".sock") {
			access = "a socket that can control the host"
		}
		broken = append(broken, fmt.Sprintf("host path %s is mounted at %s (%s)", m.Source, m.Destination, access))
	}
	return box.Verdict(v1alpha1.WallFiles, broken, unproved)
}

// Podman shows this instead of a secret that it put into the environment.
const podmanSecret = "*******"

const secretsDir = "/run/secrets"

func keysWall(config *container.Config, mounts []container.MountPoint, secrets []string) v1alpha1.WallResult {
	var broken, unproved []string
	for _, s := range secrets {
		broken = append(broken, "it was given the secret "+s)
	}
	for _, m := range mounts {
		if strings.HasPrefix(m.Destination+"/", secretsDir+"/") {
			broken = append(broken, "a secret is mounted at "+m.Destination)
		}
	}
	for _, e := range config.Env {
		if name, value, _ := strings.Cut(e, "="); value == podmanSecret || value != "" && box.LooksLikeCredential(name) {
			broken = append(broken, name+" is set in the environment")
		}
	}
	if config.Labels["com.docker.swarm.task.id"] != "" {
		unproved = append(unproved, "Docker does not say whether a container of a Swarm service was given secrets")
	}
	return box.Verdict(v1alpha1.WallKeys, broken, unproved)
}
