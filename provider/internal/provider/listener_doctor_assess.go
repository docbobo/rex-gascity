package provider

import (
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
)

// The listener assessment is the pure interpretation of one city's collected
// doctor evidence. Evidence collection stays at the existing adapters
// (readListenerPid, listenerIdentityWith, listenerstate.ReadFile and
// listenerstate.ResolveMaxAge, os.Stat, lastLogLine) in listenerDoctorCity;
// this file performs no filesystem, process, clock or environment I/O. Report
// rendering and the bounded fix path both consume the one assessment.

// listenerEvidence is the plain-value evidence one city's row collected.
type listenerEvidence struct {
	CurrentBuildID string
	MaxAge         time.Duration
	StaleAfter     time.Duration

	Pid        int
	PidBuildID string
	Identity   bool

	Document      bool
	DocumentState listenerstate.State
	DocumentAt    time.Time
	DocumentErr   string

	HasHeartbeat bool
	HeartbeatAge time.Duration
}

// listenerDocumentProblem names the reason a live same-build listener's
// document is not current, in the precedence fault rendering uses. It is set
// only for a wedged listener; runnable evidence has listenerDocumentOK.
type listenerDocumentProblem int

const (
	listenerDocumentOK listenerDocumentProblem = iota
	listenerDocumentUnreadable
	listenerDocumentMissing
	listenerDocumentFutureDated
	listenerDocumentForeignBuild
	listenerDocumentStale
)

// listenerHeartbeatProblem names the heartbeat half of a wedged listener.
type listenerHeartbeatProblem int

const (
	listenerHeartbeatOK listenerHeartbeatProblem = iota
	listenerHeartbeatMissing
	listenerHeartbeatStale
)

// listenerAssessment is the one interpretation of a city's evidence: state
// precedence, the unreadable-document policy, document acceptance through
// listenerstate.State.Verdict, and whether the sidecars are cleanup debris.
type listenerAssessment struct {
	// state is one of the four published tokens, or "" for an inspection
	// failure (which is not a listener state).
	state string
	// err is the inspection error: a document read error without a live
	// same-build listener, and only with a non-empty current build id.
	err string

	documentBuild string
	documentAge   time.Duration
	documentFresh bool
	futureDated   bool

	documentCurrent bool
	// cleanup is true when the sidecars are safe debris: no inspection
	// error, stopped state, no verified live listener, no document error and
	// a document that is not fresh.
	cleanup bool

	wrongBuildByPid  bool
	documentProblem  listenerDocumentProblem
	heartbeatProblem listenerHeartbeatProblem
}

// listenerDoctorAssess interprets one city's evidence. The precedence is
// inspection error (not a state) > wrong-build > wedged > running > stopped,
// and an empty current build id (devel/unidentified) returns stopped: no
// listener is trusted and the city is never wrong-build (REQ-012). Document
// acceptance asks listenerstate.State.Verdict, the one shared rule; presence
// only mode (MaxAge <= 0) uses AgePolicy{PresenceOnly: true} (REQ-004).
func listenerDoctorAssess(ev listenerEvidence) listenerAssessment {
	var a listenerAssessment

	if ev.Document {
		a.documentBuild = ev.DocumentState.BuildID
		a.documentAge = ev.DocumentAt.Sub(ev.DocumentState.PublishedAt)
		a.documentFresh = ev.DocumentState.Fresh(ev.DocumentAt, ev.MaxAge)
		// Future-dated beyond the reader's tolerance: the document claims a
		// publication time more than maxAge ahead of the clock (REQ-004).
		if ev.MaxAge > 0 && -a.documentAge > ev.MaxAge {
			a.futureDated = true
		}
	}

	live := ev.Identity
	sameBuildLive := live && ev.CurrentBuildID != "" && ev.PidBuildID == ev.CurrentBuildID

	// A document ReadFile error is only a listener state when a live listener
	// of this build exists (wedged). Without one, a foreign fresh document
	// cannot be ruled out, so it stays an inspection failure (REQ-005). A
	// devel build has no listener at all and is stopped with a note.
	if ev.DocumentErr != "" && !sameBuildLive && ev.CurrentBuildID != "" {
		a.err = ev.DocumentErr
	}

	a.documentCurrent = listenerDocumentAccepted(ev)

	switch {
	case a.err != "":
		a.state = ""
	case ev.CurrentBuildID == "":
		// Devel/unidentified build: no listener is trusted, never
		// wrong-build (REQ-012).
		a.state = ListenerStateStopped
	case live && ev.PidBuildID != ev.CurrentBuildID:
		a.state = ListenerStateWrongBuild
		a.wrongBuildByPid = true
	case ev.Document && a.documentFresh && a.documentBuild != ev.CurrentBuildID:
		a.state = ListenerStateWrongBuild
	case sameBuildLive:
		if ev.DocumentErr == "" && a.documentCurrent &&
			ev.HasHeartbeat && ev.HeartbeatAge <= ev.StaleAfter {
			a.state = ListenerStateRunning
		} else {
			a.state = ListenerStateWedged
			a.documentProblem = listenerDocumentProblemOf(ev, a)
			a.heartbeatProblem = listenerHeartbeatProblemOf(ev)
		}
	default:
		a.state = ListenerStateStopped
	}

	a.cleanup = a.err == "" && a.state == ListenerStateStopped && !ev.Identity &&
		ev.DocumentErr == "" && !a.documentFresh
	return a
}

// listenerDocumentAccepted reports whether the document is one the reader
// would serve. The rule is listenerstate's shared verdict; only the age policy
// differs: with the cache disabled (MaxAge <= 0) the age test is not
// applicable, so presence, parse and identity still decide.
func listenerDocumentAccepted(ev listenerEvidence) bool {
	if !ev.Document || ev.DocumentErr != "" {
		return false
	}
	policy := listenerstate.AgePolicy{Bound: ev.MaxAge}
	if ev.MaxAge <= 0 {
		policy = listenerstate.AgePolicy{PresenceOnly: true}
	}
	return ev.DocumentState.Verdict(ev.DocumentAt, ev.CurrentBuildID, policy).Accepted
}

// listenerDocumentProblemOf names the document fault of a wedged same-build
// listener in the order the operator text reports them.
func listenerDocumentProblemOf(ev listenerEvidence, a listenerAssessment) listenerDocumentProblem {
	switch {
	case ev.DocumentErr != "":
		return listenerDocumentUnreadable
	case !ev.Document:
		return listenerDocumentMissing
	case a.futureDated:
		return listenerDocumentFutureDated
	case a.documentBuild != ev.CurrentBuildID:
		return listenerDocumentForeignBuild
	case ev.MaxAge > 0 && !a.documentFresh:
		return listenerDocumentStale
	}
	return listenerDocumentOK
}

// listenerHeartbeatProblemOf names the heartbeat fault of a wedged listener.
func listenerHeartbeatProblemOf(ev listenerEvidence) listenerHeartbeatProblem {
	switch {
	case !ev.HasHeartbeat:
		return listenerHeartbeatMissing
	case ev.HeartbeatAge > ev.StaleAfter:
		return listenerHeartbeatStale
	}
	return listenerHeartbeatOK
}
