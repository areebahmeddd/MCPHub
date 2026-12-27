package evidence

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"github.com/secure-systems-lab/go-securesystemslib/dsse"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

const (
	payloadType   = "application/vnd.in-toto+json"
	statementType = "https://in-toto.io/Statement/v1"
	predicateType = "https://superbox.1mindlabs.org/containment/v1"
)

type Record struct {
	Issuer    string          `json:"issuer"`
	Pod       Pod             `json:"pod"`
	Policy    Policy          `json:"policy"`
	ExpiresAt metav1.Time     `json:"expiresAt"`
	Report    v1alpha1.Report `json:"report"`
}

type Pod struct {
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	UID       types.UID `json:"uid"`
}

type Policy struct {
	Name       string          `json:"name"`
	Generation int64           `json:"generation"`
	Mode       v1alpha1.Mode   `json:"mode"`
	Require    []v1alpha1.Wall `json:"require"`
	Allow      []string        `json:"allow,omitempty"`
}

type statement struct {
	Type          string    `json:"_type"`
	Subject       []subject `json:"subject"`
	PredicateType string    `json:"predicateType"`
	Predicate     Record    `json:"predicate"`
}

type subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// Signer uses two algorithms and both signatures must hold. Evidence may be read years later as
// an audit record, so it has to survive the day one of the two is broken.
type Signer struct {
	Classic     *ecdsa.PrivateKey
	PostQuantum *mldsa.PrivateKey
}

func (s Signer) Sign(ctx context.Context, r Record) (string, error) {
	payload, err := json.Marshal(statement{
		Type: statementType,
		Subject: []subject{{
			Name:   "pod/" + r.Pod.Namespace + "/" + r.Pod.Name,
			Digest: map[string]string{"sha256": strings.TrimPrefix(r.Report.Revision, "sha256:")},
		}},
		PredicateType: predicateType,
		Predicate:     r,
	})
	if err != nil {
		return "", err
	}
	signer, err := dsse.NewEnvelopeSigner(signingKey{s.Classic}, signingKey{s.PostQuantum})
	if err != nil {
		return "", err
	}
	envelope, err := signer.SignPayload(ctx, payloadType, payload)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(envelope)
	return string(b), err
}

type Verifier struct {
	classic, postQuantum []dsse.Verifier
}

func NewVerifier(keys ...crypto.PublicKey) (Verifier, error) {
	var v Verifier
	for _, k := range keys {
		switch k.(type) {
		case *ecdsa.PublicKey:
			v.classic = append(v.classic, publicKey{k})
		case *mldsa.PublicKey:
			v.postQuantum = append(v.postQuantum, publicKey{k})
		}
	}
	if len(v.classic) == 0 || len(v.postQuantum) == 0 {
		return Verifier{}, errors.New("need an ECDSA and an ML-DSA public key")
	}
	return v, nil
}

func ParseKeys(data []byte) ([]crypto.PublicKey, error) {
	var keys []crypto.PublicKey
	for {
		var block *pem.Block
		if block, data = pem.Decode(data); block == nil {
			break
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil, errors.New("no public keys found")
	}
	return keys, nil
}

func (v Verifier) Verify(ctx context.Context, envelope string) (*Record, error) {
	var e dsse.Envelope
	if err := json.Unmarshal([]byte(envelope), &e); err != nil {
		return nil, fmt.Errorf("read envelope: %w", err)
	}

	if e.PayloadType != payloadType {
		return nil, fmt.Errorf("unexpected payload type %q", e.PayloadType)
	}

	// One check per algorithm: two ECDSA signatures must not pass as both.
	for _, check := range []struct {
		algorithm string
		keys      []dsse.Verifier
	}{{"ECDSA", v.classic}, {"ML-DSA", v.postQuantum}} {
		verifier, err := dsse.NewEnvelopeVerifier(check.keys...)
		if err != nil {
			return nil, err
		}
		if _, err := verifier.Verify(ctx, &e); err != nil {
			return nil, fmt.Errorf("no valid %s signature by these keys", check.algorithm)
		}
	}

	payload, err := e.DecodeB64Payload()
	if err != nil {
		return nil, err
	}

	var st statement
	if err := json.Unmarshal(payload, &st); err != nil {
		return nil, fmt.Errorf("read statement: %w", err)
	}

	if st.Type != statementType || st.PredicateType != predicateType {
		return nil, fmt.Errorf("not a superbox statement: %s", st.PredicateType)
	}

	return &st.Predicate, nil
}

// digest is for ECDSA. ML-DSA signs the message itself.
func digest(data []byte) []byte {
	sum := sha512.Sum384(data)
	return sum[:]
}

type signingKey struct{ key crypto.Signer }

func (k signingKey) KeyID() (string, error) { return KeyID(k.key.Public()) }

func (k signingKey) Sign(_ context.Context, data []byte) ([]byte, error) {
	if key, ok := k.key.(*ecdsa.PrivateKey); ok {
		return ecdsa.SignASN1(rand.Reader, key, digest(data))
	}
	return k.key.Sign(rand.Reader, data, &mldsa.Options{})
}

type publicKey struct{ key crypto.PublicKey }

func (k publicKey) KeyID() (string, error)   { return KeyID(k.key) }
func (k publicKey) Public() crypto.PublicKey { return k.key }

func (k publicKey) Verify(_ context.Context, data, sig []byte) error {
	switch key := k.key.(type) {
	case *ecdsa.PublicKey:
		if !ecdsa.VerifyASN1(key, digest(data), sig) {
			return errors.New("invalid signature")
		}
		return nil
	case *mldsa.PublicKey:
		return mldsa.Verify(key, data, sig, nil)
	default:
		return fmt.Errorf("unsupported key type %T", key)
	}
}

func KeyID(key crypto.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}
