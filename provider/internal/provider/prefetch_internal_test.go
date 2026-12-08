package provider

import (
	"context"
	"testing"
)

// TestObservationCandidateUsesTheTrustPredicate pins REQ-007 / AC 9: the
// candidate a prefetch speculates on is the record revalidate reads first. A
// nameless or foreign-label record is refused by both, through one predicate,
// and revalidate reads no view for it.
func TestObservationCandidateUsesTheTrustPredicate(t *testing.T) {
	b, _, fake := newTestBinder(t, indigoWindow())
	name := SessionName("Indigo--dog-1")

	nameless := indigoBinding()
	nameless.Name = ""
	nameless.Aliases = []SessionName{name} // answers to name, but has no name of its own
	foreign := indigoBinding()
	foreign.SessionLabel = "gc:other"
	trusted := indigoBinding()
	trusted.SessionID = "session:trusted"

	if got, ok := b.observationCandidate([]Binding{nameless, foreign}, name); ok {
		t.Errorf("observationCandidate = %+v, want none: both records are untrusted", got)
	}
	got, ok := b.observationCandidate([]Binding{nameless, foreign, trusted}, name)
	if !ok || got.SessionID != "session:trusted" {
		t.Errorf("observationCandidate = %+v, %v; want the first trusted record", got, ok)
	}
	if _, ok := b.observationCandidate([]Binding{trusted}, "Other--cat-1"); ok {
		t.Error("observationCandidate picked a record that does not answer to the name")
	}

	for _, bd := range []Binding{nameless, foreign} {
		if b.trusted(bd) {
			t.Errorf("trusted(%+v) = true, want false", bd)
		}
		if _, ok, err := b.revalidate(context.Background(), fake, bd); ok || err != nil {
			t.Errorf("revalidate(%+v) = %v, %v; want false, nil", bd, ok, err)
		}
	}
	if fake.SessionViewCalls != 0 {
		t.Errorf("SessionViewCalls = %d, want 0: an untrusted record is refused before any read", fake.SessionViewCalls)
	}
}
