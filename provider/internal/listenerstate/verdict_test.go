package listenerstate

import (
	"testing"
	"time"
)

// TestVerdict covers the one acceptance seam (REQ-001, REQ-002, REQ-007):
// build identity plus the caller's age policy, with exactly one named reason
// on rejection and an empty reason when accepted (BR-2, BR-6).
func TestVerdict(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 51, 0, 0, time.UTC)
	const (
		build = "2026.12.13+abc1234"
		other = "2026.12.02+def5678"
		bound = 3 * time.Second
	)
	cases := []struct {
		name     string
		document State
		buildID  string
		policy   AgePolicy
		want     Verdict
	}{
		{
			name:     "fresh same-build document",
			document: State{BuildID: build, PublishedAt: now.Add(-time.Second)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Accepted: true},
		},
		{
			name:     "exactly at the bound in the past",
			document: State{BuildID: build, PublishedAt: now.Add(-bound)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Accepted: true},
		},
		{
			name:     "exactly at the bound in the future",
			document: State{BuildID: build, PublishedAt: now.Add(bound)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Accepted: true},
		},
		{
			name:     "one nanosecond beyond the bound in the past",
			document: State{BuildID: build, PublishedAt: now.Add(-bound - time.Nanosecond)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Reason: ReasonStale},
		},
		{
			name:     "one nanosecond beyond the bound in the future",
			document: State{BuildID: build, PublishedAt: now.Add(bound + time.Nanosecond)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Reason: ReasonFutureDated},
		},
		{
			name:     "foreign build id",
			document: State{BuildID: other, PublishedAt: now.Add(-time.Second)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Reason: ReasonBuildID},
		},
		{
			name:     "a stale and foreign document reports age first",
			document: State{BuildID: other, PublishedAt: now.Add(-bound - time.Nanosecond)},
			buildID:  build,
			policy:   AgePolicy{Bound: bound},
			want:     Verdict{Reason: ReasonStale},
		},
		{
			name:     "presence only accepts an old same-build document",
			document: State{BuildID: build, PublishedAt: now.Add(-time.Hour)},
			buildID:  build,
			policy:   AgePolicy{PresenceOnly: true},
			want:     Verdict{Accepted: true},
		},
		{
			name:     "presence only rejects a foreign build",
			document: State{BuildID: other, PublishedAt: now.Add(-time.Hour)},
			buildID:  build,
			policy:   AgePolicy{PresenceOnly: true},
			want:     Verdict{Reason: ReasonBuildID},
		},
		{
			name:     "non-positive bound skips the age test",
			document: State{BuildID: build, PublishedAt: now.Add(-time.Hour)},
			buildID:  build,
			policy:   AgePolicy{Bound: 0},
			want:     Verdict{Accepted: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.document.Verdict(now, tc.buildID, tc.policy)
			if got != tc.want {
				t.Errorf("Verdict() = %+v, want %+v", got, tc.want)
			}
			if got.Accepted != (got.Reason == "") {
				t.Errorf("Verdict() = %+v: acceptance must be an empty reason", got)
			}
		})
	}
}
