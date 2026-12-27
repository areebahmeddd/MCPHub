package token

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/spiffe/go-spiffe/v2/bundle/jwtbundle"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/evidence"
	"github.com/areebahmeddd/superbox/internal/keys"
	"github.com/areebahmeddd/superbox/internal/kube"
)

const issuerURL = "https://superbox.test"

type world struct {
	t      *testing.T
	client client.Client
	issuer *Issuer
	policy *v1alpha1.BoxPolicy
	pod    *corev1.Pod
	key    *ecdsa.PrivateKey
}

func newWorld(t *testing.T, mode v1alpha1.Mode) *world {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	w := &world{t: t}
	labels := map[string]string{"role": "agent", "openshell.ai/boundary-pair": "s1"}
	w.pod = &corev1.Pod{Namespace: "agents", Name: "a", UID: "u1", Labels: labels}
	helper := &corev1.Pod{Namespace: "agents", Name: "helper", UID: "u2", Labels: map[string]string{"openshell.ai/boundary-pair": "s1"}}
	w.policy = &v1alpha1.BoxPolicy{
		Namespace: "agents", Name: "p", UID: "p1", Generation: 1,
		Spec: v1alpha1.BoxPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"role": "agent"}},
			Mode:        mode,
			Require:     []v1alpha1.Wall{v1alpha1.WallNetwork},
			Audiences:   []string{"prod"},
		},
	}

	w.client = fake.NewClientBuilder().WithScheme(scheme).WithObjects(w.pod, helper, w.policy).
		WithInterceptorFuncs(interceptor.Funcs{Create: w.review}).Build()

	store, err := keys.Open(t.Context(), kubefake.NewClientset().CoreV1().Secrets("ns"), "keys", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	if w.key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader); err != nil {
		t.Fatal(err)
	}

	domain := spiffeid.RequireTrustDomainFromString("test.local")
	w.issuer = &Issuer{URL: issuerURL, Client: w.client, Keys: store, Authenticator: &Authenticator{
		Client: w.client, Namespaces: []string{"agents"}, Audience: "superbox",
		SPIFFE: &SPIFFE{Audience: issuerURL, TrustDomain: domain, PathPrefix: "/openshell/sandbox/", PodLabel: "openshell.ai/boundary-pair"},
	}}
	w.issuer.Authenticator.SPIFFE.bundles.Store(jwtbundle.NewSet(
		jwtbundle.FromJWTAuthorities(domain, map[string]crypto.PublicKey{"k": w.key.Public()}),
		jwtbundle.FromJWTAuthorities(spiffeid.RequireTrustDomainFromString("partner.local"), map[string]crypto.PublicKey{"k": w.key.Public()})))
	return w
}

// review plays the API server's part. The token's subject is "namespace/pod/uid".
func (w *world) review(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
	review, ok := obj.(*authenticationv1.TokenReview)
	if !ok {
		return c.Create(ctx, obj, opts...)
	}

	parsed, err := jwt.ParseSigned(review.Spec.Token, inputAlgorithms)
	if err != nil {
		return err
	}

	var claims jwt.Claims
	if err := parsed.Claims(w.key.Public(), &claims); err != nil {
		review.Status.Error = err.Error()
		return nil //nolint:nilerr // a review reports a bad token in its status
	}

	parts := strings.Split(claims.Subject, "/")
	review.Status = authenticationv1.TokenReviewStatus{
		Authenticated: true, Audiences: claims.Audience,
		User: authenticationv1.UserInfo{
			Username: "system:serviceaccount:" + parts[0] + ":runner",
			Extra: map[string]authenticationv1.ExtraValue{
				"authentication.kubernetes.io/pod-name": {parts[1]},
				"authentication.kubernetes.io/pod-uid":  {parts[2]},
			},
		},
	}

	if parts[1] == "" {
		review.Status.User.Extra = nil
	}

	return nil
}

func (w *world) sign(key *ecdsa.PrivateKey, subject, audience string, expires time.Duration, others ...string) string {
	w.t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES384, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(jwt.Claims{
		Subject: subject, Audience: append(jwt.Audience{audience}, others...), Expiry: jwt.NewNumericDate(time.Now().Add(expires)),
	}).Serialize()
	if err != nil {
		w.t.Fatal(err)
	}
	return raw
}

func (w *world) test(network v1alpha1.Status, change func(*evidence.Record)) {
	w.t.Helper()
	revision, err := kube.CurrentRevision(w.t.Context(), w.client, w.pod, w.policy)
	if err != nil {
		w.t.Fatal(err)
	}

	record := evidence.Record{
		Pod:       evidence.Pod{Namespace: "agents", Name: "a", UID: w.pod.UID},
		ExpiresAt: metav1.NewTime(time.Now().Add(time.Hour)),
		Report: v1alpha1.Report{
			Revision: revision, CheckedAt: metav1.Now(), Kernel: v1alpha1.KernelGVisor,
			Walls: []v1alpha1.WallResult{
				{Wall: v1alpha1.WallNetwork, Status: network},
				{Wall: v1alpha1.WallKernel, Status: v1alpha1.StatusProved},
				{Wall: v1alpha1.WallFiles, Status: v1alpha1.StatusBroken},
			},
		},
	}

	if change != nil {
		change(&record)
	}

	signed, err := w.issuer.Keys.Ring().Current(time.Now()).Evidence.Sign(w.t.Context(), record)
	if err != nil {
		w.t.Fatal(err)
	}

	err = w.client.Create(w.t.Context(), &v1alpha1.BoxReport{
		Namespace: "agents", Name: "a", Report: record.Report, Evidence: signed,
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

type answer struct {
	status int
	body   map[string]any
	claims claims
}

func (w *world) post(form url.Values) answer {
	w.t.Helper()
	req := httptest.NewRequestWithContext(w.t.Context(), http.MethodPost, "/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	w.issuer.Handler().ServeHTTP(rec, req)
	a := answer{status: rec.Code}
	if err := json.Unmarshal(rec.Body.Bytes(), &a.body); err != nil {
		w.t.Fatalf("%s: %v", rec.Body, err)
	}
	if raw, ok := a.body["access_token"].(string); ok {
		a.claims = w.verify(raw)
	}
	return a
}

func (w *world) verify(raw string) claims {
	w.t.Helper()
	rec := httptest.NewRecorder()
	w.issuer.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(w.t.Context(), http.MethodGet, "/keys", nil))
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(rec.Body.Bytes(), &set); err != nil {
		w.t.Fatal(err)
	}

	for _, k := range set.Keys {
		if k.Algorithm != "ES384" || !k.IsPublic() {
			w.t.Errorf("published a key for %s (public: %t)", k.Algorithm, k.IsPublic())
		}
	}

	parsed, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.ES384})
	if err != nil {
		w.t.Fatal(err)
	}

	var c claims
	if err := parsed.Claims(set, &c); err != nil {
		w.t.Fatal(err)
	}

	if err := c.Validate(jwt.Expected{Issuer: issuerURL, AnyAudience: jwt.Audience{"prod"}, Time: time.Now()}); err != nil {
		w.t.Error(err)
	}

	return c
}

func exchangeForm(token string) url.Values {
	return url.Values{"grant_type": {grantExchange}, "subject_token_type": {typeJWT}, "subject_token": {token}, "audience": {"prod"}}
}

func credentialsForm(token string) url.Values {
	return url.Values{"grant_type": {grantCredentials}, "client_assertion_type": {assertionSPIFFE}, "client_assertion": {token}, "audience": {"prod"}}
}

func TestDecisions(t *testing.T) {
	expiresIn := func(d time.Duration) func(*evidence.Record) {
		return func(r *evidence.Record) { r.ExpiresAt = metav1.NewTime(time.Now().Add(d)) }
	}

	tests := []struct {
		name          string
		test          func(*world)
		audit         v1alpha1.Status
		enforceIssues bool
	}{
		{"proved", func(w *world) { w.test(v1alpha1.StatusProved, nil) }, v1alpha1.StatusProved, true},
		{"broken", func(w *world) { w.test(v1alpha1.StatusBroken, nil) }, v1alpha1.StatusBroken, false},
		{"never tested", func(*world) {}, v1alpha1.StatusUnproved, false},
		{"expired", func(w *world) { w.test(v1alpha1.StatusProved, expiresIn(-time.Second)) }, v1alpha1.StatusUnproved, false},
		{"earlier pod", func(w *world) {
			w.test(v1alpha1.StatusProved, func(r *evidence.Record) { r.Pod.UID = "u0" })
		}, v1alpha1.StatusUnproved, false},
		{"earlier configuration", func(w *world) {
			w.test(v1alpha1.StatusProved, func(r *evidence.Record) { r.Report.Revision = "sha256:0" })
		}, v1alpha1.StatusUnproved, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			audit := newWorld(t, v1alpha1.ModeAudit)
			tt.test(audit)
			got := audit.post(exchangeForm(audit.sign(audit.key, "agents/a/u1", "superbox", time.Hour)))
			if got.status != http.StatusOK || got.claims.Box.Network != tt.audit {
				t.Errorf("Audit: %d, network = %q, want %q", got.status, got.claims.Box.Network, tt.audit)
			}
			enforce := newWorld(t, v1alpha1.ModeEnforce)
			tt.test(enforce)
			got = enforce.post(exchangeForm(enforce.sign(enforce.key, "agents/a/u1", "superbox", time.Hour)))
			if issues := got.status == http.StatusOK; issues != tt.enforceIssues {
				t.Errorf("Enforce: %d %v", got.status, got.body)
			}
		})
	}
}

func TestTokenSaysWhatTheEvidenceSays(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeAudit)
	checked := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	var revision string
	w.test(v1alpha1.StatusBroken, func(r *evidence.Record) {
		r.Report.CheckedAt, revision = metav1.NewTime(checked), r.Report.Revision
	})
	got := w.post(exchangeForm(w.sign(w.key, "agents/a/u1", "superbox", time.Hour)))
	want := boxClaim{
		Network: v1alpha1.StatusBroken, Kernel: v1alpha1.StatusProved, Files: v1alpha1.StatusBroken, Keys: v1alpha1.StatusUnproved,
		KernelType: v1alpha1.KernelGVisor, Revision: revision, CheckedAt: jwt.NewNumericDate(checked),
	}
	if !reflect.DeepEqual(got.claims.Box, want) {
		t.Errorf("box = %+v, want %+v", got.claims.Box, want)
	}
	if want := (kubernetesClaims{Namespace: "agents", Pod: "a", PodUID: "u1"}); got.claims.Kubernetes != want {
		t.Errorf("kubernetes = %+v, want %+v", got.claims.Kubernetes, want)
	}
	if got.body["expires_in"] != 300. || got.body["token_type"] != "Bearer" || got.body["issued_token_type"] != typeAccessToken {
		t.Errorf("answer = %v", got.body)
	}
}

// The reason would tell an attacker where to push.
func TestRefusalSaysLittle(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeEnforce)
	w.test(v1alpha1.StatusBroken, nil)
	got := w.post(exchangeForm(w.sign(w.key, "agents/a/u1", "superbox", time.Hour)))
	want := map[string]any{"error": "invalid_target", "error_description": "the box does not hold its required walls"}
	if !reflect.DeepEqual(got.body, want) {
		t.Errorf("got %v, want %v", got.body, want)
	}
}

func TestFinishedPodGetsNoToken(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeAudit)
	w.test(v1alpha1.StatusProved, nil)
	w.pod.Status.Phase = corev1.PodSucceeded
	if err := w.client.Status().Update(t.Context(), w.pod); err != nil {
		t.Fatal(err)
	}
	if got := w.post(exchangeForm(w.sign(w.key, "agents/a/u1", "superbox", time.Hour))); got.body["error"] != "invalid_request" {
		t.Errorf("got %d %v", got.status, got.body)
	}
}

func TestTokenDiesWithItsEvidence(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeEnforce)
	w.test(v1alpha1.StatusProved, func(r *evidence.Record) { r.ExpiresAt = metav1.NewTime(time.Now().Add(time.Minute)) })
	got := w.post(exchangeForm(w.sign(w.key, "agents/a/u1", "superbox", time.Hour)))
	if seconds, _ := got.body["expires_in"].(float64); seconds <= 0 || seconds > 60 {
		t.Errorf("expires_in = %v, want at most 60", got.body["expires_in"])
	}

	untested := newWorld(t, v1alpha1.ModeAudit)
	got = untested.post(exchangeForm(untested.sign(untested.key, "agents/a/u1", "superbox", time.Hour)))
	if seconds, _ := got.body["expires_in"].(float64); seconds <= 0 || seconds > 30 {
		t.Errorf("expires_in without evidence = %v, want at most 30", got.body["expires_in"])
	}
}

func TestSPIFFE(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeEnforce)
	w.test(v1alpha1.StatusProved, nil)
	id := "spiffe://test.local/openshell/sandbox/s1"
	got := w.post(credentialsForm(w.sign(w.key, id, issuerURL, time.Hour)))
	if got.status != http.StatusOK || got.claims.Kubernetes.Pod != "a" || got.claims.Subject != id {
		t.Errorf("%d %v %+v", got.status, got.body, got.claims)
	}

	stranger, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	for name, raw := range map[string]string{
		"signed by a stranger":  w.sign(stranger, id, issuerURL, time.Hour),
		"for another audience":  w.sign(w.key, id, "https://elsewhere.test", time.Hour),
		"expired":               w.sign(w.key, id, issuerURL, -time.Hour),
		"another trust domain":  w.sign(w.key, "spiffe://evil.local/openshell/sandbox/s1", issuerURL, time.Hour),
		"federated domain":      w.sign(w.key, "spiffe://partner.local/openshell/sandbox/s1", issuerURL, time.Hour),
		"second audience":       w.sign(w.key, id, issuerURL, time.Hour, "https://elsewhere.test"),
		"not a sandbox":         w.sign(w.key, "spiffe://test.local/ns/x/sa/y", issuerURL, time.Hour),
		"sandbox ID with a dir": w.sign(w.key, "spiffe://test.local/openshell/sandbox/s1/x", issuerURL, time.Hour),
	} {
		if got := w.post(credentialsForm(raw)); got.status != http.StatusUnauthorized {
			t.Errorf("%s: %d %v", name, got.status, got.body)
		}
	}

	form := credentialsForm(w.sign(w.key, id, issuerURL, time.Hour))
	form.Set("client_id", id)
	if got := w.post(form); got.status != http.StatusOK {
		t.Errorf("own client_id: %d %v", got.status, got.body)
	}

	form.Set("client_id", id+"2")
	if got := w.post(form); got.body["error"] != "invalid_client" {
		t.Errorf("client_id of another: %v", got.body)
	}

	if got := w.post(credentialsForm(w.sign(w.key, "spiffe://test.local/openshell/sandbox/s2", issuerURL, time.Hour))); got.body["error"] != "invalid_client" {
		t.Errorf("unknown sandbox: %v", got.body)
	}
}

func TestTwoBoxesWithOneSandboxID(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeEnforce)
	w.test(v1alpha1.StatusProved, nil)
	if err := w.client.Create(t.Context(), &corev1.Pod{Namespace: "agents", Name: "b", UID: "u3", Labels: w.pod.Labels}); err != nil {
		t.Fatal(err)
	}
	if got := w.post(credentialsForm(w.sign(w.key, "spiffe://test.local/openshell/sandbox/s1", issuerURL, time.Hour))); got.body["error"] != "invalid_client" {
		t.Errorf("got %d %v", got.status, got.body)
	}
}

func TestSPIFFEOutage(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeEnforce)
	w.test(v1alpha1.StatusProved, nil)
	w.issuer.Authenticator.SPIFFE.bundles.Store(nil)
	svid := w.sign(w.key, "spiffe://test.local/openshell/sandbox/s1", issuerURL, time.Hour)
	if got := w.post(credentialsForm(svid)); got.body["error"] != "server_error" {
		t.Errorf("JWT-SVID without a trust bundle: %d %v, want server_error", got.status, got.body)
	}
	if got := w.post(exchangeForm(w.sign(w.key, "agents/a/u1", "superbox", time.Hour))); got.status != http.StatusOK {
		t.Errorf("service account token: %d %v", got.status, got.body)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := (&SPIFFE{Socket: "tcp://127.0.0.1:1"}).Start(ctx); err != nil {
		t.Errorf("Start = %v, want nil when it is told to stop", err)
	}
}

func TestPublishedMetadata(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeAudit)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		w.issuer.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		return rec
	}
	for _, path := range []string{"/.well-known/openid-configuration", "/keys", "/evidence-keys.pem"} {
		if rec := get(path); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=300" {
			t.Errorf("%s: %d, Cache-Control %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	var discovery struct {
		Issuer  string   `json:"issuer"`
		Methods []string `json:"token_endpoint_auth_methods_supported"`
	}
	if err := json.Unmarshal(get("/.well-known/openid-configuration").Body.Bytes(), &discovery); err != nil {
		t.Fatal(err)
	}
	if discovery.Issuer != w.issuer.URL || !slices.Contains(discovery.Methods, "none") {
		t.Errorf("got %+v", discovery)
	}
}

func TestRejectedRequests(t *testing.T) {
	w := newWorld(t, v1alpha1.ModeAudit)
	valid := w.sign(w.key, "agents/a/u1", "superbox", time.Hour)
	tests := []struct {
		name   string
		change func(url.Values)
		want   string
	}{
		{"no grant type", func(f url.Values) { f.Del("grant_type") }, "invalid_request"},
		{"password grant", func(f url.Values) { f.Set("grant_type", "password") }, "unsupported_grant_type"},
		{"no token", func(f url.Values) { f.Del("subject_token") }, "invalid_request"},
		{"no audience", func(f url.Values) { f.Del("audience") }, "invalid_request"},
		{"two audiences", func(f url.Values) { f.Add("audience", "other") }, "invalid_request"},
		{"two tokens", func(f url.Values) { f.Add("subject_token", valid) }, "invalid_request"},
		{"unlisted audience", func(f url.Values) { f.Set("audience", "other") }, "invalid_target"},
		{"scope", func(f url.Values) { f.Set("scope", "admin") }, "invalid_scope"},
		{"actor token", func(f url.Values) { f.Set("actor_token", "x") }, "invalid_request"},
		{"SAML", func(f url.Values) { f.Set("subject_token_type", "urn:ietf:params:oauth:token-type:saml2") }, "invalid_request"},
		{"too large", func(f url.Values) { f.Set("subject_token", strings.Repeat("a", maxBody)) }, "invalid_request"},
		{"token for someone else", func(f url.Values) { f.Set("subject_token", w.sign(w.key, "agents/a/u1", "kubernetes", time.Hour)) }, "invalid_request"},
		{"token for others as well", func(f url.Values) {
			f.Set("subject_token", w.sign(w.key, "agents/a/u1", "superbox", time.Hour, "elsewhere"))
		}, "invalid_request"},
		{"token bound to no pod", func(f url.Values) { f.Set("subject_token", w.sign(w.key, "agents//", "superbox", time.Hour)) }, "invalid_request"},
		{"old pod's token", func(f url.Values) { f.Set("subject_token", w.sign(w.key, "agents/a/u0", "superbox", time.Hour)) }, "invalid_request"},
		{"pod without a policy", func(f url.Values) { f.Set("subject_token", w.sign(w.key, "agents/helper/u2", "superbox", time.Hour)) }, "invalid_request"},
		{"namespace not watched", func(f url.Values) { f.Set("subject_token", w.sign(w.key, "kube-system/a/u1", "superbox", time.Hour)) }, "invalid_request"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := exchangeForm(valid)
			tt.change(form)
			got := w.post(form)
			if got.body["error"] != tt.want || got.status < 400 || got.status >= 500 {
				t.Errorf("got %d %v, want %s", got.status, got.body, tt.want)
			}
		})
	}
}
