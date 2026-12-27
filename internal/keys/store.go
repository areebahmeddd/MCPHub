package keys

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
)

const (
	secretField     = "keyring.json"
	refreshInterval = time.Minute
)

// Store keeps the ring in a Secret shared by every replica. Any replica may rotate it, and the API
// server settles who wins.
type Store struct {
	secrets  typedcorev1.SecretInterface
	name     string
	lifetime time.Duration
	ring     atomic.Pointer[Ring]
}

func Open(ctx context.Context, secrets typedcorev1.SecretInterface, name string, lifetime time.Duration) (*Store, error) {
	if lifetime <= activation {
		return nil, fmt.Errorf("key lifetime must be longer than %s", activation)
	}
	s := &Store{secrets: secrets, name: name, lifetime: lifetime}
	return s, s.refresh(ctx)
}

func (s *Store) Ring() Ring { return *s.ring.Load() }

func (s *Store) Start(ctx context.Context) error {
	tick := time.NewTicker(refreshInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if err := s.refresh(ctx); err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "cannot refresh signing keys", "error", err)
			}
		}
	}
}

func (s *Store) NeedLeaderElection() bool { return false }

func (s *Store) refresh(ctx context.Context) error {
	// A lost race means another replica stored keys, so read again.
	const attempts = 3
	var err error
	for range attempts {
		if err = s.sync(ctx); !apierrors.IsConflict(err) && !apierrors.IsAlreadyExists(err) {
			return err
		}
	}
	return err
}

func (s *Store) sync(ctx context.Context) error {
	secret, err := s.secrets.Get(ctx, s.name, metav1.GetOptions{})
	missing := apierrors.IsNotFound(err)
	if err != nil && !missing {
		return err
	}

	var ring Ring
	if !missing {
		if ring, err = decode(secret.Data[secretField]); err != nil {
			return fmt.Errorf("secret %s: %w", s.name, err)
		}
	}

	ring, changed, err := ring.rotate(time.Now(), s.lifetime)
	if err != nil {
		return err
	}

	if changed {
		data, err := ring.encode()
		if err != nil {
			return err
		}
		if missing {
			_, err = s.secrets.Create(ctx, &corev1.Secret{
				Name: s.name,
				Data: map[string][]byte{secretField: data},
			}, metav1.CreateOptions{})
		} else {
			secret.Data[secretField] = data
			_, err = s.secrets.Update(ctx, secret, metav1.UpdateOptions{})
		}
		if err != nil {
			return err
		}
		slog.InfoContext(ctx, "stored new signing keys", "secret", s.name, "published", len(ring))
	}

	s.ring.Store(&ring)
	return nil
}
