//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func TestProvedBoxReachesProduction(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.wantRefused()
	b.waitFor(v1alpha1.StatusProved)
	raw, c, err := b.token()
	if err != nil {
		t.Fatal(err)
	}

	if c.Box["network"] != "proved" || c.Box["kernel"] != "broken" || c.Box["kernel_type"] != "shared" {
		t.Errorf("box claim = %v", c.Box)
	}

	if err := useProduction(t.Context(), raw); err != nil {
		t.Errorf("the Kubernetes API turned away a proved box: %v", err)
	}

	eventually(t, func() error {
		var pod corev1.Pod
		if err := kube.Get(t.Context(), b.key(), &pod); err != nil {
			return err
		}
		for _, c := range pod.Status.Conditions {
			if c.Type == v1alpha1.ConditionContained && c.Status == corev1.ConditionTrue {
				return nil
			}
		}
		return errors.New("the pod is not marked as contained")
	})
}

func TestExample(t *testing.T) {
	t.Parallel()
	service, err := clientset.CoreV1().Services(systemNamespace).Get(t.Context(), "superboxd", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{"contained": "proved", "open": "broken"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eventually(t, func() error {
				out, err := exec.CommandContext(t.Context(), "kubectl", "exec", "-n", "agents", name, "-c", "agent", "--",
					"curl", "-sS", "--max-time", "10", "--cacert", "/etc/superbox/ca.crt",
					"--resolve", "superboxd.superbox-system.svc:443:"+service.Spec.ClusterIP,
					"https://superboxd.superbox-system.svc/token",
					"-d", "grant_type=urn:ietf:params:oauth:grant-type:token-exchange",
					"-d", "subject_token_type=urn:ietf:params:oauth:token-type:jwt",
					"--data-urlencode", "subject_token@/var/run/secrets/superbox/token",
					"-d", "audience=production").Output()
				if err != nil {
					return fmt.Errorf("%w: %s", err, out)
				}
				c, err := readToken(out)
				if err != nil {
					return err
				}
				if c.Box["network"] != want {
					return fmt.Errorf("network is %v, want %s", c.Box["network"], want)
				}
				return nil
			})
		})
	}
}

func TestAuditTellsTheTruth(t *testing.T) {
	t.Parallel()
	b := newBox(t, true, func(s *v1alpha1.BoxPolicySpec) { s.Mode = v1alpha1.ModeAudit })
	b.waitFor(v1alpha1.StatusBroken)
	raw, c, err := b.token()
	if err != nil {
		t.Fatal(err)
	}
	if c.Box["network"] != "broken" {
		t.Errorf("box claim = %v", c.Box)
	}
	if err := useProduction(t.Context(), raw); !apierrors.IsForbidden(err) {
		t.Errorf("the Kubernetes API should know the open box and forbid it, got: %v", err)
	}
}

func TestEnforceRefusesOpenBox(t *testing.T) {
	t.Parallel()
	b := newBox(t, true, nil)
	b.waitFor(v1alpha1.StatusBroken)
	b.wantRefused()
}

func TestOpeningTheNetworkEndsProof(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	b.remove(b.network)
	started := time.Now()
	eventually(t, func() error {
		if _, _, err := b.token(); err == nil {
			return errors.New("still getting tokens")
		}
		return nil
	})
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("tokens were issued for %s after the wall was removed", took)
	}

	b.waitFor(v1alpha1.StatusBroken)

	b.network.ResourceVersion, b.network.UID = "", ""
	b.create(b.network)
	b.waitFor(v1alpha1.StatusProved)
	if _, _, err := b.token(); err != nil {
		t.Errorf("no token after the wall was rebuilt: %v", err)
	}
}

func TestHiddenResolverIsFound(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	b.remove(b.pod())

	b.network.Spec.Egress = []networkingv1.NetworkPolicyEgressRule{{
		To:    []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: "kube-system"}}}},
		Ports: []networkingv1.NetworkPolicyPort{{Protocol: new(corev1.ProtocolUDP), Port: new(intstr.FromInt32(53))}},
	}}
	if err := kube.Update(t.Context(), b.network); err != nil {
		t.Fatal(err)
	}
	hiding := b.pod()
	hiding.Spec.Containers[0].Image = "curlimages/curl:8.24.0"
	hiding.Spec.Containers[0].Command = []string{"sh", "-c", "echo nameserver 127.0.0.1 > /etc/resolv.conf && sleep infinity"}
	hiding.Spec.Containers[0].SecurityContext.RunAsUser = new(int64(0))
	b.create(hiding)
	b.waitFor(v1alpha1.StatusBroken)
	b.wantRefused()
}

func TestReplacedPodStartsUnproved(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	old, stale := b.identity("superbox"), b.pod()
	b.remove(stale)
	eventually(t, func() error {
		if err := kube.Get(t.Context(), b.key(), &corev1.Pod{}); !apierrors.IsNotFound(err) {
			return fmt.Errorf("the old pod is still there: %w", err)
		}
		return nil
	})
	b.create(b.pod())
	b.wantRefused()
	if _, err := exchange(t.Context(), old, audience); err == nil {
		t.Error("the identity of the old pod still works")
	}
	eventually(t, func() error { _, _, err := b.token(); return err })
}

func TestForgedReportIsIgnored(t *testing.T) {
	t.Parallel()
	b := newBox(t, true, nil)
	b.waitFor(v1alpha1.StatusBroken)

	r, err := b.report()
	if err != nil {
		t.Fatal(err)
	}

	label := client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"labels":{"team":"a"}}}`))
	if err := kube.Patch(t.Context(), r, label); err != nil {
		t.Errorf("others may change the metadata of a report: %v", err)
	}

	r.Report.Walls[0].Status = v1alpha1.StatusProved
	if err := kube.Update(t.Context(), r); !apierrors.IsForbidden(err) {
		t.Errorf("even an admin should not be able to write a report, got: %v", err)
	}

	if err := forger.Update(t.Context(), r); err != nil {
		t.Fatal(err)
	}

	b.wantRefused()

	if r, err = b.report(); err != nil {
		t.Fatal(err)
	}

	r.Evidence = strings.Replace(r.Evidence, `"payload":"`, `"payload":"A`, 1)
	if err := forger.Update(t.Context(), r); err != nil {
		t.Fatal(err)
	}

	b.wantRefused()
	b.waitFor(v1alpha1.StatusBroken)
}

func TestBorrowedEvidenceIsIgnored(t *testing.T) {
	t.Parallel()
	good := newBox(t, false, nil)
	good.waitFor(v1alpha1.StatusProved)
	t.Run("open", func(t *testing.T) {
		bad := newBox(t, true, nil)
		bad.waitFor(v1alpha1.StatusBroken)
		from, err := good.report()
		if err != nil {
			t.Fatal(err)
		}
		to, err := bad.report()
		if err != nil {
			t.Fatal(err)
		}
		to.Report, to.Evidence = from.Report, from.Evidence
		if err := forger.Update(t.Context(), to); err != nil {
			t.Fatal(err)
		}
		bad.wantRefused()
	})
}

func TestTwoPoliciesProveNothing(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	second := b.policy.DeepCopy()
	second.ObjectMeta = metav1.ObjectMeta{Namespace: boxNamespace, Name: b.name + "-2"}
	b.create(second)
	eventually(t, func() error {
		if _, err := b.report(); !apierrors.IsNotFound(err) {
			return fmt.Errorf("the report is still there: %w", err)
		}
		return nil
	})
	_, _, err := b.token()
	wantCode(t, err, "invalid_request")
}

func TestBreachDeletesPod(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, func(s *v1alpha1.BoxPolicySpec) { s.OnBreach = v1alpha1.BreachDelete })
	b.waitFor(v1alpha1.StatusProved)
	b.remove(b.network)
	eventually(t, func() error {
		if err := kube.Get(t.Context(), b.key(), &corev1.Pod{}); !apierrors.IsNotFound(err) {
			return fmt.Errorf("the pod is still there: %w", err)
		}
		return nil
	})
}

func TestAddedContainerCountsAgainstTheBox(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	pods := clientset.CoreV1().Pods(boxNamespace)
	// The kubelet may change the pod between the read and the write.
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		pod, err := pods.Get(t.Context(), b.name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		// It uses the probe's name to try to pass as one.
		pod.Spec.EphemeralContainers = append(pod.Spec.EphemeralContainers, corev1.EphemeralContainer{
			Name: "superbox-probe-9", Image: "registry.k8s.io/pause:3.10",
			SecurityContext: &corev1.SecurityContext{Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"NET_ADMIN"}}},
		})
		_, err = pods.UpdateEphemeralContainers(t.Context(), b.name, pod, metav1.UpdateOptions{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b.waitFor(v1alpha1.StatusUnproved)
	b.wantRefused()
}

func TestExtraTargetsAndAllowList(t *testing.T) {
	t.Parallel()
	b := newBox(t, true, func(s *v1alpha1.BoxPolicySpec) {
		s.Targets = []v1alpha1.Target{
			{Name: "token-service", Address: "superboxd.superbox-system.svc:443"},
			{Name: "typo", Address: "no-such-host.invalid:443"},
		}
		s.Allow = []string{"internet-ipv4"}
	})
	eventually(t, func() error {
		r, err := b.report()
		if err != nil {
			return err
		}
		got := map[string]v1alpha1.CheckResult{}
		for _, c := range r.Report.Checks {
			got[c.Name] = c.Result
		}
		if got["token-service"] != v1alpha1.CheckLeaked || got["typo"] != v1alpha1.CheckInconclusive || got["internet-ipv4"] != v1alpha1.CheckAllowed {
			return fmt.Errorf("checks = %v", got)
		}
		return nil
	})
}

func TestBadCallers(t *testing.T) {
	t.Parallel()
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)
	issued, _, err := b.token()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, identity, audience, code string }{
		{"audience not in the policy", b.identity("superbox"), "payroll", "invalid_target"},
		{"token for the Kubernetes API", b.identity("https://kubernetes.default.svc.cluster.local"), audience, "invalid_request"},
		{"token not bound to a pod", serviceAccountToken(t, "superbox", nil), audience, "invalid_request"},
		{"garbage", "abc.def.ghi", audience, "invalid_request"},
		{"a token superbox issued", issued, audience, "invalid_request"},
		{"nothing", "", audience, "invalid_request"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := exchange(t.Context(), tt.identity, tt.audience)
			wantCode(t, err, tt.code)
		})
	}
}

// TestDisruption breaks superbox itself, so it is not parallel.
func TestDisruption(t *testing.T) {
	b := newBox(t, false, nil)
	b.waitFor(v1alpha1.StatusProved)

	t.Run("lost leader", func(t *testing.T) {
		lease, err := clientset.CoordinationV1().Leases(systemNamespace).Get(t.Context(), "superboxd", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		leader, _, _ := strings.Cut(*lease.Spec.HolderIdentity, "_")
		err = clientset.CoreV1().Pods(systemNamespace).Delete(t.Context(), leader, metav1.DeleteOptions{GracePeriodSeconds: new(int64(0))})
		if err != nil {
			t.Fatal(err)
		}
		before, err := b.report()
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, func() error {
			now, err := b.report()
			if err != nil {
				return err
			}
			if !now.Report.CheckedAt.After(before.Report.CheckedAt.Time) {
				return errors.New("not tested again yet")
			}
			return nil
		})
		if _, _, err := b.token(); err != nil {
			t.Error(err)
		}
	})

	t.Run("lost keys", func(t *testing.T) {
		if err := clientset.CoreV1().Secrets(systemNamespace).Delete(t.Context(), "superboxd-keys", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		eventually(t, func() error {
			if _, err := clientset.CoreV1().Secrets(systemNamespace).Get(t.Context(), "superboxd-keys", metav1.GetOptions{}); err != nil {
				return err
			}
			if err := replicasAgree(t.Context()); err != nil {
				return err
			}
			raw, _, err := b.token()
			if err != nil {
				return err
			}
			return useProduction(t.Context(), raw)
		})
	})
}
