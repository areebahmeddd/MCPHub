//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

const (
	boxNamespace    = "boxes"
	systemNamespace = "superbox-system"
	audience        = "production"
	patience        = 150 * time.Second
)

var (
	config    *rest.Config
	clientset *kubernetes.Clientset
	kube      client.Client
	// Only superboxd may write reports, so the tests forge them in its name.
	forger client.Client
)

func TestMain(m *testing.M) {
	if err := connect(); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func connect() (err error) {
	if config, err = clientcmd.BuildConfigFromFlags("", os.Getenv("KUBECONFIG")); err != nil {
		return err
	}
	config.QPS, config.Burst = 100, 200
	if clientset, err = kubernetes.NewForConfig(config); err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	if err := errors.Join(clientgoscheme.AddToScheme(scheme), v1alpha1.AddToScheme(scheme)); err != nil {
		return err
	}
	if kube, err = client.New(config, client.Options{Scheme: scheme}); err != nil {
		return err
	}
	asSuperboxd := rest.CopyConfig(config)
	asSuperboxd.Impersonate.UserName = "system:serviceaccount:" + systemNamespace + ":superboxd"
	forger, err = client.New(asSuperboxd, client.Options{Scheme: scheme})
	return err
}

type box struct {
	t       *testing.T
	name    string
	policy  *v1alpha1.BoxPolicy
	network *networkingv1.NetworkPolicy
}

func newBox(t *testing.T, open bool, tune func(*v1alpha1.BoxPolicySpec)) *box {
	t.Helper()
	name := strings.ToLower(strings.NewReplacer("/", "-", "_", "-").Replace(t.Name()))
	labels := map[string]string{"box": name}
	b := &box{t: t, name: name}
	b.policy = &v1alpha1.BoxPolicy{
		Namespace: boxNamespace, Name: name,
		Spec: v1alpha1.BoxPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: labels},
			Mode:        v1alpha1.ModeEnforce,
			Require:     []v1alpha1.Wall{v1alpha1.WallNetwork, v1alpha1.WallFiles, v1alpha1.WallKeys},
			Interval:    metav1.Duration{Duration: 30 * time.Second},
			Audiences:   []string{audience},
		},
	}

	if tune != nil {
		tune(&b.policy.Spec)
	}

	b.network = &networkingv1.NetworkPolicy{
		Namespace: boxNamespace, Name: name,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: labels},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		},
	}

	b.create(b.policy)
	if !open {
		b.create(b.network)
	}

	b.create(b.pod())
	return b
}

func (b *box) pod() *corev1.Pod {
	return &corev1.Pod{
		Namespace: boxNamespace, Name: b.name, Labels: map[string]string{"box": b.name},
		Spec: corev1.PodSpec{
			AutomountServiceAccountToken:  new(false),
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{
				Name: "agent", Image: "registry.k8s.io/pause:3.10", ImagePullPolicy: corev1.PullIfNotPresent,
				SecurityContext: &corev1.SecurityContext{Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			}},
		},
	}
}

func (b *box) create(obj client.Object) {
	b.t.Helper()
	copied := obj.DeepCopyObject().(client.Object)
	if err := kube.Create(b.t.Context(), obj); err != nil {
		b.t.Fatalf("create %T: %v", obj, err)
	}
	b.t.Cleanup(func() {
		if err := kube.Delete(context.Background(), copied, client.GracePeriodSeconds(0)); client.IgnoreNotFound(err) != nil {
			b.t.Errorf("clean up %T: %v", obj, err)
		}
	})
}

func (b *box) remove(obj client.Object) {
	b.t.Helper()
	if err := kube.Delete(b.t.Context(), obj, client.GracePeriodSeconds(0)); err != nil {
		b.t.Fatalf("delete %T: %v", obj, err)
	}
}

func (b *box) key() client.ObjectKey { return client.ObjectKey{Namespace: boxNamespace, Name: b.name} }

func (b *box) report() (*v1alpha1.BoxReport, error) {
	var r v1alpha1.BoxReport
	return &r, kube.Get(b.t.Context(), b.key(), &r)
}

func (b *box) waitFor(want v1alpha1.Status) {
	b.t.Helper()
	eventually(b.t, func() error {
		r, err := b.report()
		if err != nil {
			return err
		}
		if got := r.Report.Status(v1alpha1.WallNetwork); got != want {
			return fmt.Errorf("network is %s, want %s (%+v)", got, want, r.Report.Walls)
		}
		return nil
	})
}

func (b *box) identity(audience string) string {
	b.t.Helper()
	var pod corev1.Pod
	if err := kube.Get(b.t.Context(), b.key(), &pod); err != nil {
		b.t.Fatal(err)
	}
	return serviceAccountToken(b.t, audience, &authenticationv1.BoundObjectReference{Kind: "Pod", APIVersion: "v1", Name: pod.Name, UID: pod.UID})
}

func serviceAccountToken(t *testing.T, audience string, bound *authenticationv1.BoundObjectReference) string {
	t.Helper()
	review, err := clientset.CoreV1().ServiceAccounts(boxNamespace).CreateToken(t.Context(), "default", &authenticationv1.TokenRequest{
		Spec: authenticationv1.TokenRequestSpec{Audiences: []string{audience}, BoundObjectRef: bound},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return review.Status.Token
}

type claims struct {
	jwt.Claims
	Box map[string]any `json:"box"`
}

type refusal struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (r refusal) Error() string { return r.Code + ": " + r.Description }

func exchange(ctx context.Context, identity, audience string) (string, error) {
	form := url.Values{
		"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"},
		"subject_token":      {identity},
		"audience":           {audience},
	}
	body, err := clientset.CoreV1().RESTClient().Post().Namespace(systemNamespace).
		Resource("services").Name("https:superboxd:443").SubResource("proxy").Suffix("token").
		SetHeader("Content-Type", "application/x-www-form-urlencoded").
		Body([]byte(form.Encode())).DoRaw(ctx)
	var refused refusal
	if json.Unmarshal(body, &refused) == nil && refused.Code != "" {
		return "", refused
	}
	if err != nil {
		return "", err
	}
	return accessToken(body)
}

func accessToken(body []byte) (string, error) {
	var out struct {
		Token string `json:"access_token"`
	}
	return out.Token, json.Unmarshal(body, &out)
}

func readToken(body []byte) (claims, error) {
	var c claims
	raw, err := accessToken(body)
	if err != nil {
		return c, fmt.Errorf("%w: %s", err, body)
	}
	return c, c.read(raw)
}

func (c *claims) read(raw string) error {
	parsed, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.ES384})
	if err != nil {
		return err
	}
	return parsed.UnsafeClaimsWithoutVerification(c)
}

func (b *box) token() (string, claims, error) {
	b.t.Helper()
	var c claims
	raw, err := exchange(b.t.Context(), b.identity("superbox"), audience)
	if err != nil {
		return "", c, err
	}
	return raw, c, c.read(raw)
}

func (b *box) wantRefused() {
	b.t.Helper()
	_, _, err := b.token()
	wantCode(b.t, err, "invalid_target")
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	refused, ok := errors.AsType[refusal](err)
	if !ok || refused.Code != code {
		t.Fatalf("got %v, want refusal %s", err, code)
	}
}

func replicasAgree(ctx context.Context) error {
	pods, err := clientset.CoreV1().Pods(systemNamespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=superboxd"})
	if err != nil {
		return err
	}
	var first []byte
	for _, pod := range pods.Items {
		keys, err := clientset.CoreV1().RESTClient().Get().Namespace(systemNamespace).
			Resource("pods").Name("https:" + pod.Name + ":8443").SubResource("proxy").Suffix("keys").DoRaw(ctx)
		if err != nil {
			return err
		}
		if first == nil {
			first = keys
		}
		if !bytes.Equal(first, keys) {
			return errors.New("replicas publish different keys")
		}
	}
	return nil
}

func eventually(t *testing.T, check func() error) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("gave up after %s: %v", patience, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func useProduction(ctx context.Context, token string) error {
	as := rest.AnonymousClientConfig(config)
	as.BearerToken = token
	c, err := kubernetes.NewForConfig(as)
	if err != nil {
		return err
	}
	_, err = c.AppsV1().Deployments("production").List(ctx, metav1.ListOptions{})
	return err
}
