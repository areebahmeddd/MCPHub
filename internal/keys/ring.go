package keys

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/areebahmeddd/superbox/internal/evidence"
)

const (
	// A new key is published this long before it signs, so that every resource has seen it.
	activation = time.Hour
	// A replaced key stays published for the longest life of evidence: twice the longest policy
	// interval.
	retention = 48 * time.Hour
)

type Key struct {
	Created  time.Time
	Token    *ecdsa.PrivateKey
	Evidence evidence.Signer
}

func generate(now time.Time) (Key, error) {
	token, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return Key{}, err
	}
	classic, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return Key{}, err
	}
	postQuantum, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return Key{}, err
	}
	return Key{
		Created:  now.UTC().Truncate(time.Second),
		Token:    token,
		Evidence: evidence.Signer{Classic: classic, PostQuantum: postQuantum},
	}, nil
}

// Ring holds the published keys, oldest first. It is never empty.
type Ring []Key

func (r Ring) Current(now time.Time) Key { return r[r.current(now)] }

func (r Ring) current(now time.Time) int {
	for i := len(r) - 1; i > 0; i-- {
		if now.Sub(r[i].Created) >= activation {
			return i
		}
	}
	return 0
}

func (r Ring) rotate(now time.Time, lifetime time.Duration) (Ring, bool, error) {
	next, changed := r, false
	for len(next) > 1 && now.Sub(next[1].Created) >= activation+retention {
		next, changed = next[1:], true
	}
	if len(next) == 0 || now.Sub(next[len(next)-1].Created) >= lifetime {
		key, err := generate(now)
		if err != nil {
			return nil, false, err
		}
		next, changed = append(slices.Clip(next), key), true
	}
	return next, changed, nil
}

func (r Ring) Verifier() (evidence.Verifier, error) { return evidence.NewVerifier(r.evidenceKeys()...) }

func (r Ring) EvidencePEM() ([]byte, error) {
	var out bytes.Buffer
	for _, k := range r.evidenceKeys() {
		der, err := x509.MarshalPKIXPublicKey(k)
		if err != nil {
			return nil, err
		}
		if err := pem.Encode(&out, &pem.Block{Type: "PUBLIC KEY", Bytes: der}); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

func (r Ring) evidenceKeys() []crypto.PublicKey {
	var keys []crypto.PublicKey
	for _, k := range r {
		keys = append(keys, k.Evidence.Classic.Public(), k.Evidence.PostQuantum.Public())
	}
	return keys
}

type storedKey struct {
	Created     time.Time `json:"created"`
	Token       []byte    `json:"token"`
	Classic     []byte    `json:"evidenceECDSA"`
	PostQuantum []byte    `json:"evidenceMLDSA"`
}

func (r Ring) encode() ([]byte, error) {
	stored := make([]storedKey, len(r))
	for i, k := range r {
		stored[i].Created = k.Created
		for _, f := range []struct {
			dst *[]byte
			key any
		}{
			{&stored[i].Token, k.Token},
			{&stored[i].Classic, k.Evidence.Classic},
			{&stored[i].PostQuantum, k.Evidence.PostQuantum},
		} {
			der, err := x509.MarshalPKCS8PrivateKey(f.key)
			if err != nil {
				return nil, err
			}
			*f.dst = der
		}
	}
	return json.Marshal(stored)
}

func decode(b []byte) (Ring, error) {
	var stored []storedKey
	if err := json.Unmarshal(b, &stored); err != nil {
		return nil, err
	}

	if len(stored) == 0 {
		return nil, errors.New("no keys stored")
	}

	ring := make(Ring, len(stored))
	for i, s := range stored {
		token, err := parse[*ecdsa.PrivateKey](s.Token)
		if err != nil {
			return nil, err
		}
		classic, err := parse[*ecdsa.PrivateKey](s.Classic)
		if err != nil {
			return nil, err
		}
		postQuantum, err := parse[*mldsa.PrivateKey](s.PostQuantum)
		if err != nil {
			return nil, err
		}
		ring[i] = Key{Created: s.Created, Token: token, Evidence: evidence.Signer{Classic: classic, PostQuantum: postQuantum}}
	}

	return ring, nil
}

func parse[K any](der []byte) (K, error) {
	var zero K
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return zero, err
	}
	k, ok := key.(K)
	if !ok {
		return zero, fmt.Errorf("stored key is a %T, not a %T", key, zero)
	}
	return k, nil
}
