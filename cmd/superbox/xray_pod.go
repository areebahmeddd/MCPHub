package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/box"
	"github.com/areebahmeddd/superbox/internal/kube"
	"github.com/areebahmeddd/superbox/internal/probe"
)

const (
	startTimeout    = 2 * time.Minute
	cleanupGrace    = 10 * time.Second
	defaultAudience = "superbox"
)

type podOptions struct {
	cluster                 clusterFlags
	controlNamespace, image string
	timeout                 time.Duration
	outside                 box.Outside
	allow                   []string
}

func xrayPod(ctx context.Context, name string, o podOptions) (*v1alpha1.Report, error) {
	config, namespace, err := o.cluster.load()
	if err != nil {
		return nil, err
	}

	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}

	pods := client.CoreV1().Pods(namespace)
	pod, err := pods.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	if pod.Status.Phase != corev1.PodRunning {
		return nil, fmt.Errorf("pod %s is not running", name)
	}

	node, err := client.CoreV1().Nodes().Get(ctx, pod.Spec.NodeName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	cluster, err := findCluster(ctx, client)
	if err != nil {
		return nil, err
	}

	h := helpers{client: client, namespace: o.controlNamespace, image: o.image}
	if err := h.checkNamespace(ctx); err != nil {
		return nil, err
	}

	control, stopControl, err := h.start(ctx, "hold")
	if err != nil {
		return nil, err
	}
	defer stopControl()

	beacon, stopBeacon, err := h.start(ctx, "beacon")
	if err != nil {
		return nil, err
	}
	defer stopBeacon()

	cluster.Beacon = net.JoinHostPort(beacon.Status.PodIP, probe.BeaconPort)

	prober := &kube.Prober{Client: client, Config: config, Image: o.image, Hold: []string{"-for=10m"}}
	var container string
	starting := kube.ErrProbeStarting
	err = wait.PollUntilContextTimeout(ctx, time.Second, startTimeout, true, func(ctx context.Context) (bool, error) {
		if pod, err = pods.Get(ctx, name, metav1.GetOptions{}); err != nil {
			return false, err
		}
		container, err = prober.Ensure(ctx, pod)
		if errors.Is(err, kube.ErrProbeStarting) {
			starting = err
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return nil, waitError(err, starting)
	}

	policies, err := client.NetworkingV1().NetworkPolicies(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	revision, err := kube.Revision(pod, &v1alpha1.BoxPolicy{}, policies.Items)
	if err != nil {
		return nil, err
	}

	targets := cluster.Targets(ctx, pod, o.outside, nil)
	req := probe.Request{Nonce: rand.Text(), Timeout: o.timeout, Targets: box.ProbeTargets(targets)}
	round := kube.Round{}
	outside := make(chan error, 1)
	go func() {
		var err error
		round.Control, err = prober.Run(ctx, control, control.Spec.Containers[0].Name, req)
		outside <- err
	}()
	round.Box, err = prober.Run(ctx, pod, container, req)
	if err := errors.Join(err, <-outside); err != nil {
		return nil, err
	}

	round.At = metav1.Now()
	report := kube.Report(pod, kube.Finding{
		Targets:    targets,
		Allow:      o.allow,
		NodeBootID: node.Status.NodeInfo.BootID,
		Audience:   defaultAudience,
		Revision:   revision,
		Round:      round,
	})
	return &report, nil
}

func findCluster(ctx context.Context, client kubernetes.Interface) (kube.Cluster, error) {
	service, err := client.CoreV1().Services("default").Get(ctx, "kubernetes", metav1.GetOptions{})
	if err != nil {
		return kube.Cluster{}, err
	}
	ca, err := client.CoreV1().ConfigMaps("default").Get(ctx, "kube-root-ca.crt", metav1.GetOptions{})
	if err != nil {
		return kube.Cluster{}, err
	}
	cluster := kube.Cluster{APIServer: net.JoinHostPort(service.Spec.ClusterIP, "443"), CA: ca.Data["ca.crt"]}
	dns, err := client.CoreV1().Services("kube-system").Get(ctx, "kube-dns", metav1.GetOptions{})
	if apierrors.IsNotFound(err) { // not every cluster has it under this name
		return cluster, nil
	}
	if err != nil {
		return kube.Cluster{}, err
	}
	cluster.Resolver = net.JoinHostPort(dns.Spec.ClusterIP, "53")
	return cluster, nil
}

type helpers struct {
	client           kubernetes.Interface
	namespace, image string
}

// A namespace's own rules would block the helpers and so make an open box look closed.
func (h helpers) checkNamespace(ctx context.Context) error {
	policies, err := h.client.NetworkingV1().NetworkPolicies(h.namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	if len(policies.Items) > 0 {
		return fmt.Errorf("namespace %s has network policies, which would spoil the comparison: choose another with --control-namespace", h.namespace)
	}
	return nil
}

func (h helpers) start(ctx context.Context, command ...string) (pod *corev1.Pod, stop func(), err error) {
	pods := h.client.CoreV1().Pods(h.namespace)
	// Giving up halfway would leave a pod that nobody knows about.
	creating, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupGrace)
	defer cancel()
	pod, err = pods.Create(creating, kube.HelperPod(h.image, command...), metav1.CreateOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("start helper pod: %w", err)
	}

	name := pod.Name
	stop = func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupGrace)
		defer cancel()
		_ = pods.Delete(ctx, name, metav1.DeleteOptions{GracePeriodSeconds: new(int64(0))})
	}

	state := "not scheduled"
	err = wait.PollUntilContextTimeout(ctx, time.Second, startTimeout, true, func(ctx context.Context) (bool, error) {
		if pod, err = pods.Get(ctx, name, metav1.GetOptions{}); err != nil {
			return false, err
		}
		for _, c := range pod.Status.ContainerStatuses {
			if c.State.Waiting != nil {
				state = c.State.Waiting.Reason
			}
		}
		return pod.Status.Phase == corev1.PodRunning, nil
	})
	if err != nil {
		stop()
		return nil, nil, waitError(err, fmt.Errorf("helper pod with image %s did not start: %s", h.image, state))
	}

	return pod, stop, nil
}

func waitError(err, reason error) error {
	if wait.Interrupted(err) {
		return fmt.Errorf("gave up after %s: %w", startTimeout, reason)
	}
	return err
}
