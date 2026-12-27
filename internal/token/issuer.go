package token

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/evidence"
	"github.com/areebahmeddd/superbox/internal/keys"
	"github.com/areebahmeddd/superbox/internal/kube"
)

const (
	// A token cannot be taken back, so it is short-lived.
	lifetime = 5 * time.Minute
	// Without usable evidence a test is probably on its way, so the box should ask again soon.
	untestedLifetime = 30 * time.Second
	// profile tells a reader how to interpret the box claim. The claim is defined by RFC 9711.
	profile = "tag:superbox.1mindlabs.org,2026:box/v1"

	algorithm = jose.ES384
)

var (
	errAudience = errors.New("the box may not request a token for this audience")
	errUnproved = errors.New("the box does not hold its required walls")
	errNotABox  = errors.New("the caller is not a box that superbox tests")
)

type claims struct {
	jwt.Claims
	Profile    string           `json:"eat_profile"`
	Box        boxClaim         `json:"box"`
	Kubernetes kubernetesClaims `json:"kubernetes"`
}

type boxClaim struct {
	Network    v1alpha1.Status  `json:"network"`
	Kernel     v1alpha1.Status  `json:"kernel"`
	Files      v1alpha1.Status  `json:"files"`
	Keys       v1alpha1.Status  `json:"keys"`
	KernelType v1alpha1.Kernel  `json:"kernel_type"`
	Revision   string           `json:"revision,omitempty"`
	CheckedAt  *jwt.NumericDate `json:"checked_at,omitempty"`
}

type kubernetesClaims struct {
	Namespace string    `json:"namespace"`
	Pod       string    `json:"pod"`
	PodUID    types.UID `json:"pod_uid"`
}

type Issuer struct {
	URL           string
	Client        client.Reader
	Authenticator *Authenticator
	Keys          *keys.Store
}

type issued struct {
	token   string
	expires time.Duration
}

func (i *Issuer) issue(ctx context.Context, raw, clientID, audience string) (issued, error) {
	who, err := i.Authenticator.authenticate(ctx, raw)
	if err == nil && clientID != "" && clientID != who.id {
		err = fmt.Errorf("%w: client_id is not %s", errCaller, who.id)
	}
	if errors.Is(err, errCaller) {
		requests.WithLabelValues("", decisionRejected).Inc()
	}
	if err != nil {
		return issued{}, err
	}

	pod, policy, err := i.box(ctx, who.pods)
	if errors.Is(err, errNotABox) {
		requests.WithLabelValues("", decisionRejected).Inc()
		slog.WarnContext(ctx, "token refused", "caller", who.id, "audience", audience, "reason", err)
	}
	if err != nil {
		return issued{}, err
	}

	log := slog.With("namespace", pod.Namespace, "pod", pod.Name, "caller", who.id, "audience", audience, "mode", policy.Spec.Mode)
	if !slices.Contains(policy.Spec.Audiences, audience) {
		requests.WithLabelValues(pod.Namespace, decisionRejected).Inc()
		log.WarnContext(ctx, "token refused", "reason", errAudience)
		return issued{}, errAudience
	}

	verifier, err := i.Keys.Ring().Verifier()
	if err != nil {
		return issued{}, err
	}

	// Without usable evidence the record stays empty, which reads as unproved.
	var record evidence.Record
	reason := "a required wall does not hold"
	revision, err := kube.CurrentRevision(ctx, i.Client, pod, policy)
	if err != nil {
		return issued{}, err
	}

	if found, err := kube.Evidence(ctx, i.Client, verifier, pod, revision); err != nil {
		reason = err.Error()
	} else {
		record = *found
	}

	decision := decisionIssued
	if unmet := record.Report.Unmet(policy.Spec.Require); len(unmet) > 0 {
		log = log.With("reason", reason, "unmet", unmet)
		if policy.Spec.Mode == v1alpha1.ModeEnforce {
			requests.WithLabelValues(pod.Namespace, decisionRefused).Inc()
			log.WarnContext(ctx, "token refused")
			return issued{}, errUnproved
		}
		decision = decisionWouldRefuse
	}

	out, err := i.sign(who.id, audience, pod, record)
	if err != nil {
		return issued{}, err
	}

	requests.WithLabelValues(pod.Namespace, decision).Inc()
	if decision == decisionWouldRefuse {
		log.WarnContext(ctx, "token issued, but Enforce would refuse it")
	} else {
		log.InfoContext(ctx, "token issued")
	}

	return out, nil
}

// A platform may run helper pods under the same sandbox ID, but only the box itself is under a
// policy.
func (i *Issuer) box(ctx context.Context, pods []corev1.Pod) (*corev1.Pod, *v1alpha1.BoxPolicy, error) {
	var pod *corev1.Pod
	var policy *v1alpha1.BoxPolicy
	for n := range pods {
		if kube.Finished(&pods[n]) {
			continue
		}
		p, err := kube.PolicyFor(ctx, i.Client, &pods[n])
		switch {
		case errors.Is(err, kube.ErrNoPolicy):
		case err != nil:
			return nil, nil, fmt.Errorf("%w: %w", errNotABox, err)
		case pod != nil:
			return nil, nil, fmt.Errorf("%w: both %s and %s match", errNotABox, pod.Name, pods[n].Name)
		default:
			pod, policy = &pods[n], p
		}
	}
	if pod == nil {
		return nil, nil, errNotABox
	}
	return pod, policy, nil
}

func (i *Issuer) sign(subject, audience string, pod *corev1.Pod, record evidence.Record) (issued, error) {
	now := time.Now()
	report := &record.Report
	body := claims{
		Issuer:    i.URL,
		Subject:   subject,
		Audience:  jwt.Audience{audience},
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		ID:        rand.Text(),
		Profile:   profile,
		Box: boxClaim{
			Network:    report.Status(v1alpha1.WallNetwork),
			Kernel:     report.Status(v1alpha1.WallKernel),
			Files:      report.Status(v1alpha1.WallFiles),
			Keys:       report.Status(v1alpha1.WallKeys),
			KernelType: v1alpha1.KernelUnknown,
		},
		Kubernetes: kubernetesClaims{Namespace: pod.Namespace, Pod: pod.Name, PodUID: pod.UID},
	}

	expiry := now.Add(untestedLifetime)
	if report.Revision != "" {
		expiry = now.Add(lifetime)
		body.Box.KernelType = report.Kernel
		body.Box.Revision = report.Revision
		body.Box.CheckedAt = jwt.NewNumericDate(report.CheckedAt.Time)
		if record.ExpiresAt.Time.Before(expiry) {
			expiry = record.ExpiresAt.Time
		}
	}

	body.Expiry = jwt.NewNumericDate(expiry)

	key := i.Keys.Ring().Current(now)
	id, err := evidence.KeyID(key.Token.Public())
	if err != nil {
		return issued{}, err
	}

	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: algorithm, Key: jose.JSONWebKey{Key: key.Token, KeyID: id}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		return issued{}, err
	}

	token, err := jwt.Signed(signer).Claims(body).Serialize()
	return issued{token: token, expires: expiry.Sub(now)}, err
}

// Only ES384 keys belong here: some API servers reject an issuer altogether if its key set has a
// key of a kind they do not know, such as ML-DSA.
func (i *Issuer) jwks() (jose.JSONWebKeySet, error) {
	var set jose.JSONWebKeySet
	for _, k := range i.Keys.Ring() {
		id, err := evidence.KeyID(k.Token.Public())
		if err != nil {
			return set, err
		}
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: k.Token.Public(), KeyID: id, Algorithm: string(algorithm), Use: "sig"})
	}
	return set, nil
}
