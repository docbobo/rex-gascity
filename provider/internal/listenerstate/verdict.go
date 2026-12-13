package listenerstate

import "time"

// AgePolicy is the age half of a document verdict. Bound is the two-sided
// freshness window; <= 0 means no age check. PresenceOnly is the doctor's
// GC_REX_LISTENER_MAX_AGE=0 answer: a parsed same-build document is accepted
// regardless of published_at.
type AgePolicy struct {
	Bound        time.Duration
	PresenceOnly bool
}

// Verdict is the answer for one parsed document: accepted, or rejected with
// exactly one named reason.
type Verdict struct {
	Accepted bool
	Reason   string
}

// Rejection reasons, named once beside the rule that produces them. They are
// classification vocabulary; callers keep their own operator-facing text.
const (
	ReasonBuildID     = "build id"
	ReasonFutureDated = "future dated"
	ReasonStale       = "stale"
)

// Verdict decides whether a parsed document is served for buildID. It is pure:
// no file, process, clock or environment I/O. Absence and read/parse errors
// stay with ReadFile.
//
// Age is checked before identity, through Fresh, so its boundaries are
// unchanged: exactly at the bound is accepted, one nanosecond beyond it in
// either direction is stale or future-dated, and a caller that disables the
// age test accepts an old document whose build id still matches.
func (s State) Verdict(now time.Time, buildID string, p AgePolicy) Verdict {
	if !p.PresenceOnly && p.Bound > 0 && !s.Fresh(now, p.Bound) {
		if now.Sub(s.PublishedAt) > p.Bound {
			return Verdict{Reason: ReasonStale}
		}
		return Verdict{Reason: ReasonFutureDated}
	}
	if s.BuildID != buildID {
		return Verdict{Reason: ReasonBuildID}
	}
	return Verdict{Accepted: true}
}
