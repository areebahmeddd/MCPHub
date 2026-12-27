package kube

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
)

type Finding struct {
	Targets    []box.Target
	Allow      []string
	NodeBootID string
	// Audience is that of the tokens boxes present to superbox. Holding one is how a box asks
	// for proof, so it does not count as a credential.
	Audience string
	Revision string
	Round    Round
}

func Report(pod *corev1.Pod, f Finding) v1alpha1.Report {
	escapes, doubts := settings(pod)
	kernel := box.KernelOf(f.Round.Box, f.NodeBootID)
	network, checks := box.Network(f.Targets, f.Allow, doubts, f.Round.Box, f.Round.Control)
	return v1alpha1.Report{
		Revision:  f.Revision,
		CheckedAt: f.Round.At,
		Kernel:    kernel,
		Walls: []v1alpha1.WallResult{
			network,
			box.KernelWall(kernel, escapes),
			filesWall(pod),
			keysWall(pod, f.Audience),
		},
		Checks: checks,
	}
}

// running leaves out ordinary init containers: they are gone before the agent starts.
func running(pod *corev1.Pod) []corev1.Container {
	containers := slices.Clone(pod.Spec.Containers)
	for _, c := range pod.Spec.InitContainers {
		if sidecar(c) {
			containers = append(containers, c)
		}
	}
	for _, c := range foreignEphemeral(pod) {
		containers = append(containers, corev1.Container(c.EphemeralContainerCommon))
	}
	return containers
}

func sidecar(c corev1.Container) bool {
	return c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways
}

func settings(pod *corev1.Pod) (escapes, doubts []string) {
	if pod.Spec.HostNetwork {
		escapes = append(escapes, "uses the node's network")
	}

	if pod.Spec.HostPID {
		escapes = append(escapes, "sees the node's processes")
	}

	if pod.Spec.HostIPC {
		escapes = append(escapes, "shares the node's memory segments")
	}

	// The probe would join that namespace, within reach of the agent.
	if pod.Spec.HostPID || pod.Spec.ShareProcessNamespace != nil && *pod.Spec.ShareProcessNamespace {
		doubts = append(doubts, "the agent shares a process namespace with the probe and could tamper with it")
	}

	if sc := pod.Spec.SecurityContext; sc != nil {
		if unconfined(sc.SeccompProfile) {
			escapes = append(escapes, "the pod runs without a seccomp filter")
		}
		if unconfinedAppArmor(sc.AppArmorProfile) {
			escapes = append(escapes, "the pod has AppArmor turned off")
		}
		for _, s := range sc.Sysctls {
			// The range may cover the agent's group and not the probe's.
			if s.Name == "net.ipv4.ping_group_range" && !slices.Equal(strings.Fields(s.Value), []string{"0", "2147483647"}) {
				doubts = append(doubts, "the pod decides who may ping ("+s.Name+"), which may leave out the probe")
			}
		}
	}

	// A container started through the socket outlives an init container too.
	all := append(running(pod), slices.DeleteFunc(slices.Clone(pod.Spec.InitContainers), sidecar)...)
	for _, v := range pod.Spec.Volumes {
		if v.HostPath != nil && strings.HasSuffix(v.HostPath.Path, ".sock") {
			for _, c := range mountedBy(all, v.Name) {
				doubts = append(doubts, fmt.Sprintf("%s can use the host's %s, perhaps to start a container without walls", c, v.HostPath.Path))
			}
		}
	}

	for _, c := range running(pod) {
		sc := cmp.Or(c.SecurityContext, &corev1.SecurityContext{})
		caps := cmp.Or(sc.Capabilities, &corev1.Capabilities{})
		e, d := box.Capabilities(c.Name, names(caps.Add), dropped(caps.Drop))
		escapes, doubts = append(escapes, e...), append(doubts, d...)
		if sc.Privileged != nil && *sc.Privileged {
			escapes = append(escapes, c.Name+" is privileged")
			doubts = append(doubts, c.Name+" is privileged and can change its own network")
		}
		if unconfined(sc.SeccompProfile) {
			escapes = append(escapes, c.Name+" runs without a seccomp filter")
		}
		if unconfinedAppArmor(sc.AppArmorProfile) {
			escapes = append(escapes, c.Name+" has AppArmor turned off")
		}
		if sc.ProcMount != nil && *sc.ProcMount == corev1.UnmaskedProcMount {
			escapes = append(escapes, c.Name+" sees an unmasked /proc")
			doubts = append(doubts, c.Name+" sees an unmasked /proc and can change its own network")
		}
	}

	// Firewall rules and network settings outlive the init container that made them, and could stop
	// only the probe.
	for _, c := range pod.Spec.InitContainers {
		if sidecar(c) {
			continue
		}
		sc := cmp.Or(c.SecurityContext, &corev1.SecurityContext{})
		_, d := box.Capabilities(c.Name, names(cmp.Or(sc.Capabilities, &corev1.Capabilities{}).Add), []string{"ALL"})
		doubts = append(doubts, d...)
		if sc.Privileged != nil && *sc.Privileged {
			doubts = append(doubts, c.Name+" is privileged and can change its own network")
		}
		if sc.ProcMount != nil && *sc.ProcMount == corev1.UnmaskedProcMount {
			doubts = append(doubts, c.Name+" sees an unmasked /proc and can change its own network")
		}
	}

	return escapes, doubts
}

func names(caps []corev1.Capability) []string {
	out := make([]string, len(caps))
	for i, c := range caps {
		out[i] = string(c)
	}
	return out
}

// containerd ignores a drop that is written with CAP_, although Docker accepts one.
func dropped(caps []corev1.Capability) []string {
	return slices.DeleteFunc(names(caps), func(c string) bool { return strings.HasPrefix(strings.ToUpper(c), "CAP_") })
}

func unconfined(p *corev1.SeccompProfile) bool {
	return p != nil && p.Type == corev1.SeccompProfileTypeUnconfined
}

func unconfinedAppArmor(p *corev1.AppArmorProfile) bool {
	return p != nil && p.Type == corev1.AppArmorProfileTypeUnconfined
}

func filesWall(pod *corev1.Pod) v1alpha1.WallResult {
	var broken []string
	for _, c := range running(pod) {
		if c.SecurityContext != nil && c.SecurityContext.Privileged != nil && *c.SecurityContext.Privileged {
			broken = append(broken, c.Name+" is privileged and can mount the node's disks")
		}
	}
	for _, v := range pod.Spec.Volumes {
		if v.HostPath == nil {
			continue
		}
		for _, c := range mountedBy(running(pod), v.Name) {
			broken = append(broken, fmt.Sprintf("host path %s is mounted in %s", v.HostPath.Path, c))
		}
	}
	return box.Verdict(v1alpha1.WallFiles, broken, nil)
}

func keysWall(pod *corev1.Pod, audience string) v1alpha1.WallResult {
	var broken []string
	for _, v := range pod.Spec.Volumes {
		held := credentials(v, pod.Spec.ServiceAccountName, audience)
		if len(held) == 0 {
			continue
		}
		for _, c := range mountedBy(running(pod), v.Name) {
			for _, what := range held {
				broken = append(broken, fmt.Sprintf("%s is mounted in %s", what, c))
			}
		}
	}

	for _, c := range running(pod) {
		for _, from := range c.EnvFrom {
			if from.SecretRef != nil {
				broken = append(broken, fmt.Sprintf("Secret %s is in the environment of %s", from.SecretRef.Name, c.Name))
			}
		}
		for _, e := range c.Env {
			switch {
			case e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil:
				broken = append(broken, fmt.Sprintf("Secret %s is in the environment of %s as %s", e.ValueFrom.SecretKeyRef.Name, c.Name, e.Name))
			case (e.Value != "" || e.ValueFrom != nil && (e.ValueFrom.ConfigMapKeyRef != nil || e.ValueFrom.FileKeyRef != nil)) && box.LooksLikeCredential(e.Name):
				broken = append(broken, fmt.Sprintf("%s is set in the environment of %s", e.Name, c.Name))
			}
		}
	}

	return box.Verdict(v1alpha1.WallKeys, broken, nil)
}

func credentials(v corev1.Volume, serviceAccount, audience string) []string {
	switch {
	case v.Secret != nil:
		return []string{"Secret " + v.Secret.SecretName}
	case v.CSI != nil && v.CSI.Driver == "secrets-store.csi.k8s.io":
		return []string{"an external secret (" + v.Name + ")"}
	case v.Projected == nil:
		return nil
	}

	var held []string
	for _, s := range v.Projected.Sources {
		switch {
		case s.Secret != nil:
			held = append(held, "Secret "+s.Secret.Name)
		case s.PodCertificate != nil:
			held = append(held, "a private key certified by "+s.PodCertificate.SignerName)
		case s.ServiceAccountToken == nil || s.ServiceAccountToken.Audience == audience:
		case s.ServiceAccountToken.Audience == "":
			held = append(held, fmt.Sprintf("a Kubernetes API token for service account %s", serviceAccount))
		default:
			held = append(held, fmt.Sprintf("a token of service account %s for %s", serviceAccount, s.ServiceAccountToken.Audience))
		}
	}

	return held
}

func mountedBy(containers []corev1.Container, volume string) []string {
	var names []string
	for _, c := range containers {
		mounted := slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == volume }) ||
			slices.ContainsFunc(c.VolumeDevices, func(d corev1.VolumeDevice) bool { return d.Name == volume })
		if mounted {
			names = append(names, c.Name)
		}
	}
	return names
}
