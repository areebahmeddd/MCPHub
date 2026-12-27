package kube

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/probe"
)

func agentPod(change func(*corev1.Pod)) *corev1.Pod {
	pod := &corev1.Pod{
		Namespace: "agents", Name: "a", UID: "1", Labels: map[string]string{"role": "agent"},
		Spec: corev1.PodSpec{
			ServiceAccountName: "runner",
			Containers:         []corev1.Container{{Name: "agent", Image: "agent:1"}},
		},
		Status: corev1.PodStatus{
			PodIPs:            []corev1.PodIP{{IP: "10.0.0.1"}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "agent", ContainerID: "c1"}},
		},
	}
	if change != nil {
		change(pod)
	}
	return pod
}

func mount(pod *corev1.Pod, source corev1.VolumeSource) {
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{Name: "v", VolumeSource: source})
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "v", MountPath: "/v"})
}

func projectedToken(audience string) corev1.VolumeSource {
	return corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
		{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Audience: audience, Path: "token"}},
	}}}
}

func TestNetworkNeedsNetRawDropped(t *testing.T) {
	for dropped, doubted := range map[corev1.Capability]bool{
		"NET_RAW": false, "net_raw": false, "ALL": false, "all": false,
		"CAP_NET_RAW": true, "cap_net_raw": true, "CAP_ALL": true, "CHOWN": true,
	} {
		_, doubts := settings(agentPod(func(p *corev1.Pod) {
			p.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{dropped}}}
		}))
		if got := len(doubts) > 0; got != doubted {
			t.Errorf("dropping %s: doubts = %v", dropped, doubts)
		}
	}
}

func TestReportReadsSettings(t *testing.T) {
	const (
		proved = v1alpha1.StatusProved
		broken = v1alpha1.StatusBroken
	)
	hostPath := corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/var/log"}}
	tests := []struct {
		name                string
		change              func(*corev1.Pod)
		kernel, files, keys v1alpha1.Status
		reason              string
	}{
		{"nothing special", nil, proved, proved, proved, "agent can forge network packets"},
		{"host path", func(p *corev1.Pod) { mount(p, hostPath) }, proved, broken, proved, "/var/log"},
		{"container runtime's socket", func(p *corev1.Pod) {
			mount(p, corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/run/containerd/containerd.sock"}})
		}, proved, broken, proved, "without walls"},
		{"container runtime's socket during setup", func(p *corev1.Pod) {
			mount(p, corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/run/containerd/containerd.sock"}})
			p.Spec.InitContainers = []corev1.Container{{Name: "setup", VolumeMounts: p.Spec.Containers[0].VolumeMounts}}
			p.Spec.Containers[0].VolumeMounts = nil
		}, proved, proved, proved, "setup can use the host's /run/containerd/containerd.sock"},
		{"unmasked /proc", func(p *corev1.Pod) {
			p.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{ProcMount: new(corev1.UnmaskedProcMount)}
		}, broken, proved, proved, "agent sees an unmasked /proc and can change its own network"},
		{"unmasked /proc during setup", func(p *corev1.Pod) {
			p.Spec.InitContainers = []corev1.Container{{Name: "setup", SecurityContext: &corev1.SecurityContext{ProcMount: new(corev1.UnmaskedProcMount)}}}
		}, proved, proved, proved, "setup sees an unmasked /proc and can change its own network"},
		{"host path nobody mounts", func(p *corev1.Pod) {
			p.Spec.Volumes = []corev1.Volume{{Name: "v", VolumeSource: hostPath}}
		}, proved, proved, proved, ""},
		{"secret volume", func(p *corev1.Pod) {
			mount(p, corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "db"}})
		}, proved, proved, broken, "Secret db"},
		{"token for the Kubernetes API", func(p *corev1.Pod) { mount(p, projectedToken("")) }, proved, proved, broken, "Kubernetes API token"},
		{"token for a cloud", func(p *corev1.Pod) { mount(p, projectedToken("sts.amazonaws.com")) }, proved, proved, broken, "sts.amazonaws.com"},
		{"token for superbox", func(p *corev1.Pod) { mount(p, projectedToken("superbox")) }, proved, proved, proved, ""},
		{"secret in the environment", func(p *corev1.Pod) {
			p.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "X", ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{Name: "llm"},
			}}}
		}, proved, proved, broken, "Secret llm"},
		{"whole secret in the environment", func(p *corev1.Pod) {
			p.Spec.Containers[0].EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{
				Name: "all",
			}}}
		}, proved, proved, broken, "Secret all"},
		{"plain credential", func(p *corev1.Pod) {
			p.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "GITHUB_TOKEN", Value: "hunter2"}}
		}, proved, proved, broken, "GITHUB_TOKEN"},
		{"credential from a ConfigMap", func(p *corev1.Pod) {
			p.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "API_KEY", ValueFrom: &corev1.EnvVarSource{
				ConfigMapKeyRef: &corev1.ConfigMapKeySelector{Name: "settings"},
			}}}
		}, proved, proved, broken, "API_KEY"},
		{"credential from a file", func(p *corev1.Pod) {
			p.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "API_KEY", ValueFrom: &corev1.EnvVarSource{FileKeyRef: &corev1.FileKeySelector{}}}}
		}, proved, proved, broken, "API_KEY"},
		{"certificate for the pod", func(p *corev1.Pod) {
			mount(p, corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{
				{PodCertificate: &corev1.PodCertificateProjection{SignerName: "example.com/mesh"}},
			}}})
		}, proved, proved, broken, "example.com/mesh"},
		{"node's processes", func(p *corev1.Pod) { p.Spec.HostPID = true }, broken, proved, proved, "processes"},
		{"processes shared with the probe", func(p *corev1.Pod) { p.Spec.ShareProcessNamespace = new(true) }, proved, proved, proved, "tamper"},
		{"privileged sidecar", func(p *corev1.Pod) {
			p.Spec.InitContainers = []corev1.Container{{
				Name: "mesh", RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
				SecurityContext: &corev1.SecurityContext{Privileged: new(true)},
			}}
		}, broken, broken, proved, "mesh is privileged"},
		{"privileged setup that has finished", func(p *corev1.Pod) {
			p.Spec.InitContainers = []corev1.Container{{Name: "setup", SecurityContext: &corev1.SecurityContext{Privileged: new(true)}}}
		}, proved, proved, proved, "setup is privileged and can change its own network"},
		{"firewall set up by an init container", func(p *corev1.Pod) {
			p.Spec.InitContainers = []corev1.Container{{Name: "setup", SecurityContext: &corev1.SecurityContext{
				Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"NET_ADMIN"}},
			}}}
		}, proved, proved, proved, "setup can change its own network (NET_ADMIN)"},
		{"ping kept from the probe", func(p *corev1.Pod) {
			p.Spec.SecurityContext = &corev1.PodSecurityContext{Sysctls: []corev1.Sysctl{{Name: "net.ipv4.ping_group_range", Value: "1000 1000"}}}
		}, proved, proved, proved, "the pod decides who may ping"},
		{"node's network", func(p *corev1.Pod) { p.Spec.HostNetwork = true }, broken, proved, proved, "node's network"},
		{"added capability", func(p *corev1.Pod) {
			p.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"SYS_PTRACE"}}}
		}, broken, proved, proved, "SYS_PTRACE"},
		{"container added by someone else", func(p *corev1.Pod) {
			p.Spec.EphemeralContainers = []corev1.EphemeralContainer{{
				Name: "superbox-probe-1", SecurityContext: &corev1.SecurityContext{Privileged: new(true)},
			}}
		}, broken, broken, proved, "superbox-probe-1 is privileged"},
		{"no AppArmor", func(p *corev1.Pod) {
			p.Spec.SecurityContext = &corev1.PodSecurityContext{AppArmorProfile: &corev1.AppArmorProfile{Type: corev1.AppArmorProfileTypeUnconfined}}
		}, broken, proved, proved, "AppArmor"},
		{"no seccomp", func(p *corev1.Pod) {
			p.Spec.SecurityContext = &corev1.PodSecurityContext{SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined}}
		}, broken, proved, proved, "seccomp"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Report(agentPod(tt.change), Finding{
				NodeBootID: "node", Audience: "superbox",
				Round: Round{Box: probe.Response{BootID: "vm"}},
			})
			var reasons []string
			for wall, want := range map[v1alpha1.Wall]v1alpha1.Status{
				v1alpha1.WallKernel: tt.kernel, v1alpha1.WallFiles: tt.files, v1alpha1.WallKeys: tt.keys,
			} {
				if got.Status(wall) != want {
					t.Errorf("%s = %s, want %s", wall, got.Status(wall), want)
				}
			}
			for _, w := range got.Walls {
				reasons = append(reasons, w.Reasons...)
			}
			all := strings.Join(reasons, "\n")
			if !strings.Contains(all, tt.reason) {
				t.Errorf("reasons do not mention %q:\n%s", tt.reason, all)
			}
			if strings.Contains(all, "hunter2") {
				t.Error("a report must never hold the value of a credential")
			}
		})
	}
}
