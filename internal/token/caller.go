package token

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var errCaller = errors.New("the presented token is not valid")

type caller struct {
	id   string
	pods []corev1.Pod
}

var inputAlgorithms = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512,
	jose.ES256, jose.ES384, jose.ES512,
	jose.PS256, jose.PS384, jose.PS512,
	jose.MLDSA44, jose.MLDSA65, jose.MLDSA87,
}

type Authenticator struct {
	Client     client.Client
	Namespaces []string
	Audience   string
	SPIFFE     *SPIFFE
}

func (a *Authenticator) authenticate(ctx context.Context, raw string) (caller, error) {
	// Read the claims first only to choose who verifies them, and to turn away hopeless tokens
	// without asking the API server.
	parsed, err := jwt.ParseSigned(raw, inputAlgorithms)
	if err != nil {
		return caller{}, fmt.Errorf("%w: %w", errCaller, err)
	}

	var claims jwt.Claims
	if err := parsed.UnsafeClaimsWithoutVerification(&claims); err != nil {
		return caller{}, fmt.Errorf("%w: %w", errCaller, err)
	}

	// Whoever else a token is meant for could present it here as well (RFC 10070).
	if len(claims.Audience) != 1 {
		return caller{}, fmt.Errorf("%w: it must have exactly one audience", errCaller)
	}

	if strings.HasPrefix(claims.Subject, "spiffe://") {
		if a.SPIFFE == nil {
			return caller{}, fmt.Errorf("%w: SPIFFE is not enabled", errCaller)
		}
		return a.SPIFFE.authenticate(ctx, a.Client, raw)
	}

	if err := claims.ValidateWithLeeway(jwt.Expected{AnyAudience: jwt.Audience{a.Audience}, Time: time.Now()}, jwt.DefaultLeeway); err != nil {
		return caller{}, fmt.Errorf("%w: %w", errCaller, err)
	}

	return a.serviceAccount(ctx, raw)
}

func (a *Authenticator) serviceAccount(ctx context.Context, raw string) (caller, error) {
	review := authenticationv1.TokenReview{Spec: authenticationv1.TokenReviewSpec{Token: raw, Audiences: []string{a.Audience}}}
	if err := a.Client.Create(ctx, &review); err != nil {
		return caller{}, fmt.Errorf("review token: %w", err)
	}

	user := review.Status.User
	if !review.Status.Authenticated || !slices.Contains(review.Status.Audiences, a.Audience) {
		return caller{}, fmt.Errorf("%w: %s", errCaller, review.Status.Error)
	}

	parts := strings.Split(user.Username, ":")
	name, uid := first(user.Extra["authentication.kubernetes.io/pod-name"]), first(user.Extra["authentication.kubernetes.io/pod-uid"])
	if len(parts) != 4 || parts[0] != "system" || parts[1] != "serviceaccount" || name == "" || uid == "" {
		return caller{}, fmt.Errorf("%w: it is not bound to a pod", errCaller)
	}

	if !slices.Contains(a.Namespaces, parts[2]) {
		return caller{id: user.Username}, nil
	}

	var pod corev1.Pod
	err := a.Client.Get(ctx, client.ObjectKey{Namespace: parts[2], Name: name}, &pod)
	if client.IgnoreNotFound(err) != nil {
		return caller{}, fmt.Errorf("find pod: %w", err)
	}
	if err != nil || pod.UID != types.UID(uid) {
		return caller{}, fmt.Errorf("%w: its pod is gone", errCaller)
	}

	return caller{id: user.Username, pods: []corev1.Pod{pod}}, nil
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
