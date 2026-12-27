package keys

import (
	"testing"
	"time"
)

const lifetime = 30 * 24 * time.Hour

func TestRotation(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	step := func(r Ring, at time.Time, wantChange bool, wantKeys int) Ring {
		t.Helper()
		next, changed, err := r.rotate(at, lifetime)
		if err != nil {
			t.Fatal(err)
		}
		if changed != wantChange || len(next) != wantKeys {
			t.Fatalf("at %s: changed = %v with %d keys, want %v with %d", at.Sub(start), changed, len(next), wantChange, wantKeys)
		}
		return next
	}

	first := step(nil, start, true, 1)
	if !first.Current(start).Created.Equal(start) {
		t.Error("the first key must sign at once")
	}

	step(first, start.Add(lifetime-time.Second), false, 1)

	replaced := start.Add(lifetime)
	both := step(first, replaced, true, 2)
	if got := both.Current(replaced.Add(activation - time.Second)); !got.Created.Equal(start) {
		t.Error("a new key signed before it had been published for long enough")
	}

	if got := both.Current(replaced.Add(activation)); !got.Created.Equal(replaced) {
		t.Error("the new key did not take over")
	}

	// Evidence lives for up to 48 hours, and resources reload keys within the hour.
	if activation != time.Hour || retention != 48*time.Hour {
		t.Errorf("activation = %s, retention = %s", activation, retention)
	}

	step(both, replaced.Add(activation+retention-time.Second), false, 2)
	step(both, replaced.Add(activation+retention), true, 1)
}

func TestRingSurvivesStorage(t *testing.T) {
	ring, _, err := Ring(nil).rotate(time.Now(), lifetime)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ring.encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].Token.Equal(ring[0].Token) || !got[0].Evidence.Classic.Equal(ring[0].Evidence.Classic) ||
		!got[0].Evidence.PostQuantum.Equal(ring[0].Evidence.PostQuantum) || !got[0].Created.Equal(ring[0].Created) {
		t.Error("the ring changed in storage")
	}
	for _, bad := range []string{"", "[]", "{}", `[{"token":"AAAA"}]`} {
		if _, err := decode([]byte(bad)); err == nil {
			t.Errorf("decoded %q", bad)
		}
	}
}
