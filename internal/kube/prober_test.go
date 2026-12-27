package kube

import (
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestEnsure(t *testing.T) {
	state := func(s corev1.ContainerState) func(*corev1.Pod) {
		return func(p *corev1.Pod) {
			p.Status.EphemeralContainerStatuses = append(p.Status.EphemeralContainerStatuses, corev1.ContainerStatus{
				Name: p.Spec.EphemeralContainers[len(p.Spec.EphemeralContainers)-1].Name, State: s,
			})
		}
	}

	pod := agentPod(nil)
	client := fake.NewClientset(pod)
	p := &Prober{Client: client, Image: "probe:1"}
	step := func(wantName string, wantProbes int, wantErr error) {
		t.Helper()
		name, err := p.Ensure(t.Context(), pod)
		if name != wantName || !errors.Is(err, wantErr) {
			t.Fatalf("got %q, %v; want %q, %v", name, err, wantName, wantErr)
		}
		if pod, err = client.CoreV1().Pods("agents").Get(t.Context(), "a", metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
		if len(pod.Spec.EphemeralContainers) != wantProbes {
			t.Fatalf("%d probes, want %d", len(pod.Spec.EphemeralContainers), wantProbes)
		}
	}

	update := func(change func(*corev1.Pod)) {
		t.Helper()
		change(pod)
		if err := client.Tracker().Update(corev1.SchemeGroupVersion.WithResource("pods"), pod, "agents"); err != nil {
			t.Fatal(err)
		}
	}

	step("", 1, ErrProbeStarting)
	step("", 1, ErrProbeStarting)
	update(state(corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}))
	step("superbox-probe-1", 1, nil)
	update(func(pod *corev1.Pod) {
		pod.Status.EphemeralContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
	})
	step("", 2, ErrProbeStarting)
	p.Image = "probe:2"
	step("", 3, ErrProbeStarting)
	for n := 4; n < 3+maxCrashes; n++ {
		update(state(corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}))
		step("", n, ErrProbeStarting)
	}

	update(state(corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}))
	if _, err := p.Ensure(t.Context(), pod); err == nil || errors.Is(err, ErrProbeStarting) {
		t.Errorf("did not give up: %v", err)
	}

	update(func(pod *corev1.Pod) {
		for i := range pod.Status.EphemeralContainerStatuses {
			pod.Status.EphemeralContainerStatuses[i].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				StartedAt: metav1.Unix(0, 0), FinishedAt: metav1.Unix(600, 0),
			}}
		}
	})
	step("", len(pod.Spec.EphemeralContainers)+1, ErrProbeStarting)
}

func TestEnsureStopsAtAWebhookThatChangesTheProbe(t *testing.T) {
	pod := agentPod(nil)
	client := fake.NewClientset(pod)
	stored := 0
	client.PrependReactor("update", "pods/ephemeralcontainers", func(action clienttesting.Action) (bool, runtime.Object, error) {
		update := action.(clienttesting.UpdateActionImpl)
		if len(update.UpdateOptions.DryRun) == 0 {
			stored++
		}
		changed := update.GetObject().(*corev1.Pod).DeepCopy()
		changed.Spec.EphemeralContainers[0].Image = "mirror.example.com/probe:1"
		return true, changed, nil
	})
	p := &Prober{Client: client, Image: "probe:1"}
	for range 3 {
		if _, err := p.Ensure(t.Context(), pod); err == nil || errors.Is(err, ErrProbeStarting) || !strings.Contains(err.Error(), "mirror.example.com") {
			t.Fatalf("err = %v", err)
		}
	}
	if stored != 0 {
		t.Errorf("%d probes were left in the pod", stored)
	}
}
