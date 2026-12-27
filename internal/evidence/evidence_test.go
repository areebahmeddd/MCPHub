package evidence

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func newSigner(t *testing.T) Signer {
	t.Helper()
	classic, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	postQuantum, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	return Signer{Classic: classic, PostQuantum: postQuantum}
}

func (s Signer) keys() []crypto.PublicKey {
	return []crypto.PublicKey{s.Classic.Public(), s.PostQuantum.Public()}
}

var record = Record{
	Issuer: "https://superbox.test",
	Pod:    Pod{Namespace: "agents", Name: "a", UID: "1"},
	Report: v1alpha1.Report{Revision: "sha256:abc", Kernel: v1alpha1.KernelVM},
}

type envelope struct {
	PayloadType string           `json:"payloadType"`
	Payload     string           `json:"payload"`
	Signatures  []map[string]any `json:"signatures"`
}

func TestVerify(t *testing.T) {
	good, other := newSigner(t), newSigner(t)
	signed, err := good.Sign(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}

	mixed, err := Signer{Classic: good.Classic, PostQuantum: other.PostQuantum}.Sign(t.Context(), record)
	if err != nil {
		t.Fatal(err)
	}

	edit := func(change func(*envelope)) string {
		var e envelope
		if err := json.Unmarshal([]byte(signed), &e); err != nil {
			t.Fatal(err)
		}
		change(&e)
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	tests := []struct {
		name     string
		envelope string
		ok       bool
	}{
		{"genuine", signed, true},
		{"only ECDSA", edit(func(e *envelope) { e.Signatures = e.Signatures[:1] }), false},
		{"only ML-DSA", edit(func(e *envelope) { e.Signatures = e.Signatures[1:] }), false},
		{"ECDSA twice", edit(func(e *envelope) { e.Signatures[1] = e.Signatures[0] }), false},
		{"ML-DSA by a stranger", mixed, false},
		{"changed payload", edit(func(e *envelope) {
			b, _ := base64.StdEncoding.DecodeString(e.Payload)
			e.Payload = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(b), "abc", "abd", 1)))
		}), false},
		{"changed type", edit(func(e *envelope) { e.PayloadType = "text/plain" }), false},
		{"not an envelope", "hello", false},
		{"empty", "", false},
	}

	verifier, err := NewVerifier(good.keys()...)
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := verifier.Verify(t.Context(), tt.envelope)
			if (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok = %v", err, tt.ok)
			}
			if tt.ok && (got.Pod != record.Pod || got.Report.Revision != record.Report.Revision) {
				t.Errorf("got %+v", got)
			}
		})
	}
}

func TestVerifierNeedsBothAlgorithms(t *testing.T) {
	s := newSigner(t)
	if _, err := NewVerifier(s.Classic.Public()); err == nil {
		t.Error("accepted ECDSA alone")
	}
	if _, err := NewVerifier(s.PostQuantum.Public()); err == nil {
		t.Error("accepted ML-DSA alone")
	}
}

func TestParseKeys(t *testing.T) {
	var data []byte
	for _, k := range newSigner(t).keys() {
		der, err := x509.MarshalPKIXPublicKey(k)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})...)
	}
	keys, err := ParseKeys(data)
	if err != nil || len(keys) != 2 {
		t.Fatalf("got %d keys, %v", len(keys), err)
	}
	if _, err := ParseKeys([]byte("nothing here")); err == nil {
		t.Error("accepted a file without keys")
	}
}
