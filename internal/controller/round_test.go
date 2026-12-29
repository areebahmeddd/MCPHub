package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/keys"
	"github.com/areebahmeddd/superbox/internal/kube"
	"github.com/areebahmeddd/superbox/internal/probe"
)

// roundTest runs whole rounds. Only the probe's answer is made up: the control is real, and its one
// required target is a port of this machine.
type roundTest struct {
	*Reconciler
	pod     *corev1.Pod
	policy  *v1alpha1.BoxPolicy
	answers func(round int) (probe.Outcome, error)
	during  func()
	count   int
}

func newRoundTest(t *testing.T, answers func(round int) (probe.Outcome, error)) *roundTest {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	rt := &roundTest{pod: pod("a", corev1.PodRunning, ""), policy: policy("p", agents), answers: answers}
	rt.pod.Spec.NodeName = "node"
	rt.pod.Spec.Containers = []corev1.Container{{Name: "agent", SecurityContext: &corev1.SecurityContext{
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}}}
	addProbe(t, rt.pod)
	rt.policy.Spec.Interval.Duration = time.Hour
	rt.policy.Spec.Require = []v1alpha1.Wall{v1alpha1.WallNetwork}
	rt.policy.Spec.Allow = []string{"kubernetes-api", "other-pods"}
	rt.policy.Spec.Targets = []v1alpha1.Target{{Name: "db", Address: listener.Addr().String()}}

	server := httptest.NewServer(http.HandlerFunc(rt.exec))
	t.Cleanup(server.Close)
	config := &rest.Config{Host: server.URL}
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	store, err := keys.Open(t.Context(), kubefake.NewClientset().CoreV1().Secrets("ns"), "keys", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, rt.pod, rt.policy, &corev1.Node{Name: "node"})
	rt.Reconciler = &Reconciler{
		Client: c, Live: c, Keys: store, Events: events.NewFakeRecorder(100), Timeout: 200 * time.Millisecond,
		Prober: &kube.Prober{Client: clientset, Config: config, Image: "probe"},
	}
	return rt
}

func addProbe(t *testing.T, pod *corev1.Pod) {
	t.Helper()
	clientset := kubefake.NewClientset(pod.DeepCopy())
	_, _ = (&kube.Prober{Client: clientset, Image: "probe"}).Ensure(t.Context(), pod)
	added, err := clientset.CoreV1().Pods(pod.Namespace).Get(t.Context(), pod.Name, metav1.GetOptions{})
	if err != nil || len(added.Spec.EphemeralContainers) != 1 {
		t.Fatalf("the probe was not added: %v", err)
	}
	pod.Spec.EphemeralContainers = added.Spec.EphemeralContainers
	pod.Status.EphemeralContainerStatuses = []corev1.ContainerStatus{{
		Name: added.Spec.EphemeralContainers[0].Name, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}
}

func (rt *roundTest) exec(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{Subprotocols: []string{"v5.channel.k8s.io"}}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	rt.count++
	if rt.during != nil {
		rt.during()
	}
	const stdout, status = 1, 3
	result := metav1.Status{Status: metav1.StatusSuccess}
	outcome, err := rt.answers(rt.count)
	if err != nil {
		result = metav1.Status{Status: metav1.StatusFailure, Message: err.Error()}
	} else {
		var req probe.Request
		_ = json.Unmarshal([]byte(r.URL.Query()["command"][2]), &req)
		resp := probe.Response{Nonce: req.Nonce}
		for _, target := range req.Targets {
			resp.Results = append(resp.Results, probe.Result{Name: target.Name, Outcome: outcome})
		}
		output, _ := json.Marshal(resp)
		_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte{stdout}, output...))
	}
	message, _ := json.Marshal(result)
	_ = conn.WriteMessage(websocket.BinaryMessage, append([]byte{status}, message...))
	_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
}

// reconcile returns when the box is due next.
func (rt *roundTest) reconcile(t *testing.T) time.Duration {
	t.Helper()
	next, err := rt.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rt.pod)})
	if err != nil {
		t.Fatal(err)
	}
	return next.RequeueAfter
}

func (rt *roundTest) network(t *testing.T) v1alpha1.Status {
	t.Helper()
	var report v1alpha1.BoxReport
	if err := rt.Get(t.Context(), client.ObjectKeyFromObject(rt.pod), &report); client.IgnoreNotFound(err) != nil {
		t.Fatal(err)
	}
	return report.Report.Status(v1alpha1.WallNetwork)
}

func always(outcome probe.Outcome) func(int) (probe.Outcome, error) {
	return func(int) (probe.Outcome, error) { return outcome, nil }
}

func TestRound(t *testing.T) {
	for name, tt := range map[string]struct {
		answer probe.Outcome
		change func(*roundTest)
		want   v1alpha1.Status
	}{
		"blocked, although the control got through": {probe.Stopped, nil, v1alpha1.StatusProved},
		"reached": {probe.Reached, nil, v1alpha1.StatusBroken},
		"neither got through": {probe.Stopped, func(rt *roundTest) {
			rt.policy.Spec.Targets[0].Address = "127.0.0.1:1"
		}, v1alpha1.StatusUnproved},
	} {
		t.Run(name, func(t *testing.T) {
			rt := newRoundTest(t, always(tt.answer))
			if tt.change != nil {
				tt.change(rt)
				if err := rt.Update(t.Context(), rt.policy); err != nil {
					t.Fatal(err)
				}
			}
			rt.reconcile(t)
			if got := rt.network(t); got != tt.want {
				t.Errorf("network = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestRoundOfABoxThatChangesIsDiscarded(t *testing.T) {
	rt := newRoundTest(t, always(probe.Stopped))
	rt.during = func() {
		restarted := rt.pod.DeepCopy()
		restarted.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "agent", ContainerID: "c2"}}
		if err := rt.Status().Patch(t.Context(), restarted, client.MergeFrom(rt.pod)); err != nil {
			t.Error(err)
		}
	}
	rt.reconcile(t)
	var reports v1alpha1.BoxReportList
	if err := rt.List(t.Context(), &reports); err != nil || len(reports.Items) != 0 {
		t.Errorf("reports = %v, error = %v", reports.Items, err)
	}
}

// Each failure changes the pod's condition, and that change brings the box back at once.
func TestFailingBoxHasToWait(t *testing.T) {
	rt := newRoundTest(t, func(round int) (probe.Outcome, error) {
		return "", fmt.Errorf("failed to start exec %d", round)
	})
	for range 5 {
		if next := rt.reconcile(t); next <= 0 || next > retryDelay {
			t.Errorf("due in %s", next)
		}
	}
	if rt.count != 1 {
		t.Errorf("%d rounds, want 1", rt.count)
	}
}

func TestInconclusiveBoxIsTestedAgainSoon(t *testing.T) {
	rt := newRoundTest(t, always(probe.Unclear))
	if next := rt.reconcile(t); next != retryDelay {
		t.Errorf("due in %s, want %s", next, retryDelay)
	}
	if next := rt.reconcile(t); next > retryDelay || rt.count != 1 {
		t.Errorf("due in %s after %d rounds", next, rt.count)
	}
}

func TestInconclusiveRoundKeepsProof(t *testing.T) {
	rt := newRoundTest(t, func(round int) (probe.Outcome, error) {
		if round == 1 {
			return probe.Stopped, nil
		}
		return probe.Unclear, nil
	})
	if next := rt.reconcile(t); next != time.Hour {
		t.Errorf("due in %s, want the interval", next)
	}
	rt.policy.Spec.Interval.Duration = 0
	if err := rt.Update(t.Context(), rt.policy); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time is too early for another round
		if next := rt.reconcile(t); next <= 0 || next > retryDelay {
			t.Errorf("due in %s", next)
		}
	}
	if got := rt.network(t); got != v1alpha1.StatusProved || rt.count != 2 {
		t.Errorf("network = %s after %d rounds", got, rt.count)
	}
}

func TestRecoveredBoxWaitsForTheInterval(t *testing.T) {
	rt := newRoundTest(t, func(round int) (probe.Outcome, error) {
		if round == 1 {
			return "", errors.New("exec failed")
		}
		return probe.Stopped, nil
	})
	time.Sleep(rt.reconcile(t))
	for range 2 {
		if next := rt.reconcile(t); next < time.Hour-time.Minute || rt.count != 2 {
			t.Errorf("due in %s after %d rounds", next, rt.count)
		}
	}
}

func TestReportThatCannotBeStored(t *testing.T) {
	for name, tt := range map[string]struct {
		answer    probe.Outcome
		action    v1alpha1.BreachAction
		kept      bool
		contained corev1.ConditionStatus // none if the pod is deleted
	}{
		"still closed":                {probe.Stopped, v1alpha1.BreachDelete, true, corev1.ConditionTrue},
		"open":                        {probe.Reached, v1alpha1.BreachReport, false, corev1.ConditionFalse},
		"open, with onBreach: Delete": {probe.Reached, v1alpha1.BreachDelete, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			rt := newRoundTest(t, func(round int) (probe.Outcome, error) {
				if round == 1 {
					return probe.Stopped, nil
				}
				return tt.answer, nil
			})
			rt.reconcile(t)
			rt.policy.Spec.Interval.Duration, rt.policy.Spec.Mode, rt.policy.Spec.OnBreach = 0, v1alpha1.ModeEnforce, tt.action
			if err := rt.Update(t.Context(), rt.policy); err != nil {
				t.Fatal(err)
			}

			refused := errors.New("refused")
			rt.Client = interceptor.NewClient(rt.Client.(client.WithWatch), interceptor.Funcs{
				Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error { return refused },
			})
			key := client.ObjectKeyFromObject(rt.pod)
			if _, err := rt.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); !errors.Is(err, refused) || rt.count != 2 {
				t.Errorf("error = %v after %d rounds, want one that brings the pod back", err, rt.count)
			}

			if err := rt.Get(t.Context(), key, &v1alpha1.BoxReport{}); client.IgnoreNotFound(err) != nil || (err == nil) != tt.kept {
				t.Errorf("reading the earlier report: %v, want it kept = %v", err, tt.kept)
			}
			var got corev1.Pod
			switch err := rt.Get(t.Context(), key, &got); {
			case tt.contained == "":
				if !apierrors.IsNotFound(err) {
					t.Errorf("the pod is still there: %v", err)
				}
			case err != nil:
				t.Fatal(err)
			case kube.Condition(&got).Status != tt.contained:
				t.Errorf("condition = %+v, want %s", kube.Condition(&got), tt.contained)
			}
		})
	}
}

// The interval would be an hour, but a new leader does not know that the last round settled nothing.
func TestNewLeaderFinishesWhatWasUndecided(t *testing.T) {
	for name, tt := range map[string]struct {
		answer probe.Outcome
		rounds int
	}{
		"undecided": {probe.Unclear, 2}, "proved": {probe.Stopped, 1}, "broken": {probe.Reached, 1},
	} {
		t.Run(name, func(t *testing.T) {
			rt := newRoundTest(t, always(tt.answer))
			rt.reconcile(t)
			rt.schedule = schedule{}
			if next := rt.reconcile(t); rt.count != tt.rounds || next <= 0 {
				t.Errorf("due in %s after %d rounds, want %d", next, rt.count, tt.rounds)
			}
		})
	}
}
