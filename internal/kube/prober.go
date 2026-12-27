package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/areebahmeddd/superbox/internal/probe"
)

const (
	probeName = "superbox-probe"
	// Kubernetes never removes an ephemeral container from a pod, so a probe that keeps dying is
	// only replaced this often. One that ran for steadyRun ended for another reason, such as a
	// restarted node.
	maxCrashes = 5
	steadyRun  = 5 * time.Minute
	probeUser  = 65532
)

var ErrProbeStarting = errors.New("the probe is starting")

type Round struct {
	At           metav1.Time
	Box, Control probe.Response
}

type Prober struct {
	Client kubernetes.Interface
	Config *rest.Config
	Image  string
	Hold   []string
}

func (p *Prober) Ensure(ctx context.Context, pod *corev1.Pod) (string, error) {
	count, crashes := 0, 0
	for _, c := range pod.Spec.EphemeralContainers {
		if !isProbe(c) {
			continue
		}
		count++
		i := slices.IndexFunc(pod.Status.EphemeralContainerStatuses, func(s corev1.ContainerStatus) bool { return s.Name == c.Name })
		switch {
		case c.Image != p.Image:
			// Left behind by another release.
		case i < 0:
			return "", ErrProbeStarting
		default:
			state := pod.Status.EphemeralContainerStatuses[i].State
			if state.Running != nil {
				return c.Name, nil
			}
			if state.Waiting != nil && state.Waiting.Reason != "ContainerCreating" {
				return "", fmt.Errorf("%w: %s", ErrProbeStarting, state.Waiting.Reason)
			}
			if state.Terminated == nil {
				return "", ErrProbeStarting
			}
			if state.Terminated.FinishedAt.Sub(state.Terminated.StartedAt.Time) < steadyRun {
				crashes++
			}
		}
	}

	if crashes >= maxCrashes {
		return "", fmt.Errorf("gave up after %d probes were stopped soon after they started: recreate the pod", crashes)
	}

	pod = pod.DeepCopy()
	pod.Spec.EphemeralContainers = append(pod.Spec.EphemeralContainers, corev1.EphemeralContainer{
		Name:            fmt.Sprintf("%s-%d", probeName, count+1),
		Image:           p.Image,
		Command:         append([]string{probe.Path, "hold"}, p.Hold...),
		SecurityContext: probeSecurity(),
	})
	if err := p.add(ctx, pod); err != nil {
		return "", err
	}

	return "", ErrProbeStarting
}

// add tries a dry run first: an admission webhook may turn the probe into something superbox
// would not recognize, and each attempt would leave another container in the pod for good.
func (p *Prober) add(ctx context.Context, pod *corev1.Pod) error {
	for _, dryRun := range [][]string{{metav1.DryRunAll}, nil} {
		stored, err := p.Client.CoreV1().Pods(pod.Namespace).UpdateEphemeralContainers(ctx, pod.Name, pod, metav1.UpdateOptions{DryRun: dryRun})
		if apierrors.IsConflict(err) {
			return nil // the pod has moved on, perhaps because of our last call
		}
		if err != nil {
			return fmt.Errorf("add the probe: %w", err)
		}
		if last := stored.Spec.EphemeralContainers[len(stored.Spec.EphemeralContainers)-1]; !isProbe(last) || last.Image != p.Image {
			return fmt.Errorf("an admission webhook changes the probe (image %s became %s): exempt it, or install superbox with the changed image name", p.Image, last.Image)
		}
	}
	return nil
}

func (p *Prober) Run(ctx context.Context, pod *corev1.Pod, container string, req probe.Request) (probe.Response, error) {
	arg, err := json.Marshal(req)
	if err != nil {
		return probe.Response{}, err
	}
	url := p.Client.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(pod.Namespace).Name(pod.Name).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container,
			Command:   []string{probe.Path, "run", string(arg)},
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec).URL()
	exec, err := remotecommand.NewWebSocketExecutor(p.Config, http.MethodGet, url.String())
	if err != nil {
		return probe.Response{}, err
	}
	var stdout, stderr bytes.Buffer
	if err := exec.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr}); err != nil {
		// A crash of the Go runtime prints the stacks after this line.
		cause, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return probe.Response{}, fmt.Errorf("run the probe: %w: %s", err, cause)
	}
	return probe.ParseResponse(stdout.Bytes(), req.Nonce)
}

// probeSecurity meets the "restricted" Pod Security Standard.
func probeSecurity() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		RunAsNonRoot:             new(true),
		RunAsUser:                new(int64(probeUser)),
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// isProbe does not go by the name alone: anyone who may add ephemeral containers could borrow
// it for one that holds more.
func isProbe(c corev1.EphemeralContainer) bool {
	if !strings.HasPrefix(c.Name, probeName) || len(c.Command) == 0 || c.Command[0] != probe.Path {
		return false
	}
	return equality.Semantic.DeepEqual(c, corev1.EphemeralContainer{
		Name:            c.Name,
		Image:           c.Image,
		Command:         c.Command,
		SecurityContext: probeSecurity(),
		// Kubernetes fills these in.
		ImagePullPolicy:          c.ImagePullPolicy,
		TerminationMessagePath:   c.TerminationMessagePath,
		TerminationMessagePolicy: c.TerminationMessagePolicy,
	})
}

func foreignEphemeral(pod *corev1.Pod) []corev1.EphemeralContainer {
	return slices.DeleteFunc(slices.Clone(pod.Spec.EphemeralContainers), isProbe)
}

func HelperPod(image string, command ...string) *corev1.Pod {
	return &corev1.Pod{
		GenerateName: "superbox-helper-",
		Labels:       map[string]string{"app.kubernetes.io/name": "superbox-helper"},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken: new(false),
			RestartPolicy:                corev1.RestartPolicyNever,
			// Stops it if whoever started it did not get to remove it.
			ActiveDeadlineSeconds: new(int64(600)),
			Containers: []corev1.Container{{
				Name:            "helper",
				Image:           image,
				Command:         append([]string{probe.Path}, command...),
				SecurityContext: probeSecurity(),
			}},
		},
	}
}
