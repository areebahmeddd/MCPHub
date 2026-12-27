package keys

import (
	"testing"
	"testing/synctest"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestReplicasShareKeys(t *testing.T) {
	secrets := fake.NewClientset().CoreV1().Secrets("ns")
	a, err := Open(t.Context(), secrets, "keys", lifetime)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.Context(), secrets, "keys", lifetime)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Ring()[0].Token.Equal(b.Ring()[0].Token) {
		t.Error("replicas made different keys")
	}
	if _, err := Open(t.Context(), secrets, "keys", time.Minute); err == nil {
		t.Error("accepted a lifetime shorter than activation")
	}
}

func TestDeletedKeysAreReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		secrets := fake.NewClientset().CoreV1().Secrets("ns")
		s, err := Open(t.Context(), secrets, "keys", lifetime)
		if err != nil {
			t.Fatal(err)
		}
		old := s.Ring()[0].Token
		if err := secrets.Delete(t.Context(), "keys", metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		go func() { _ = s.Start(t.Context()) }()
		time.Sleep(refreshInterval)
		synctest.Wait()
		if s.Ring()[0].Token.Equal(old) {
			t.Error("still signing with a deleted key")
		}
	})
}
