package provider

import (
	"errors"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
)

// assessNow is the fixed clock every assessment fixture is measured against.
var assessNow = time.Date(2026, 12, 17, 7, 0, 0, 0, time.UTC)

// assessDocument returns a parsed listener document published age before
// assessNow (a negative age is future-dated). The assessment reads only
// BuildID and PublishedAt from it.
func assessDocument(buildID string, age time.Duration) listenerstate.State {
	return listenerstate.State{
		Schema:      listenerstate.SchemaV2,
		BuildID:     buildID,
		PublishedAt: assessNow.Add(-age),
	}
}

// assessBase is the evidence of a stopped city with no listener evidence at
// all, under the current build and the default bounds.
func assessBase() listenerEvidence {
	return listenerEvidence{
		CurrentBuildID: testListenerBuildID,
		MaxAge:         listenerstate.DefaultMaxAge,
		StaleAfter:     10 * time.Minute,
		DocumentAt:     assessNow,
	}
}

// liveSameBuild adds a verified live listener of the current build at pid 42.
func liveSameBuild(ev *listenerEvidence) {
	ev.Identity = true
	ev.Pid = 42
	ev.PidBuildID = ev.CurrentBuildID
}

// TestListenerAssessmentPrecedence pins EX-1, EX-2, EX-3, EX-5 and the devel
// guard on the pure assessment: inspection error (not a state) > wrong-build >
// wedged > running > stopped.
func TestListenerAssessmentPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(*listenerEvidence)
		state    string
		err      string
		wrongPid bool
		docProb  listenerDocumentProblem
		hbProb   listenerHeartbeatProblem
		current  bool
	}{
		{
			name: "running: live same-build listener, current document, in-window heartbeat",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateRunning,
			current: true,
		},
		{
			name: "wrong-build pid outranks a fresh same-build document (EX-1)",
			mutate: func(ev *listenerEvidence) {
				ev.Identity = true
				ev.Pid = 42
				ev.PidBuildID = doctorOtherBuildID
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:    ListenerStateWrongBuild,
			wrongPid: true,
			current:  true,
		},
		{
			name: "wrong-build fresh foreign document without a live pid",
			mutate: func(ev *listenerEvidence) {
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Second)
			},
			state: ListenerStateWrongBuild,
		},
		{
			name: "wedged unreadable document with a live same-build listener",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.DocumentErr = "listenerstate: malformed document"
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateWedged,
			docProb: listenerDocumentUnreadable,
		},
		{
			name: "wedged missing document",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateWedged,
			docProb: listenerDocumentMissing,
		},
		{
			name: "wedged stale document",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, 10*time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateWedged,
			docProb: listenerDocumentStale,
		},
		{
			name: "wedged future-dated document",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, -10*time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateWedged,
			docProb: listenerDocumentFutureDated,
		},
		{
			name: "wedged stale foreign document beside a same-build listener",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, 10*time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateWedged,
			docProb: listenerDocumentForeignBuild,
		},
		{
			name: "wedged missing heartbeat",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
			},
			state:   ListenerStateWedged,
			hbProb:  listenerHeartbeatMissing,
			current: true,
		},
		{
			name: "wedged stale heartbeat",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Hour
			},
			state:   ListenerStateWedged,
			hbProb:  listenerHeartbeatStale,
			current: true,
		},
		{
			name:   "stopped city with no listener evidence",
			mutate: func(ev *listenerEvidence) {},
			state:  ListenerStateStopped,
		},
		{
			name: "stopped dead pid record of another build is not wrong-build",
			mutate: func(ev *listenerEvidence) {
				ev.Pid = doctorDeadPid
				ev.PidBuildID = doctorOtherBuildID
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Hour)
			},
			state: ListenerStateStopped,
		},
		{
			name: "devel build returns stopped, never wrong-build",
			mutate: func(ev *listenerEvidence) {
				ev.CurrentBuildID = ""
				ev.Identity = true
				ev.Pid = 42
				ev.PidBuildID = doctorOtherBuildID
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state: ListenerStateStopped,
		},
		{
			name: "document read error without a live listener is an inspection failure",
			mutate: func(ev *listenerEvidence) {
				ev.DocumentErr = "listenerstate: read state.json: malformed"
			},
			state: "",
			err:   "listenerstate: read state.json: malformed",
		},
		{
			name: "document read error beside a foreign-build live pid is an inspection failure",
			mutate: func(ev *listenerEvidence) {
				ev.Identity = true
				ev.Pid = 42
				ev.PidBuildID = doctorOtherBuildID
				ev.DocumentErr = "listenerstate: malformed"
			},
			state: "",
			err:   "listenerstate: malformed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := assessBase()
			tt.mutate(&ev)
			got := listenerDoctorAssess(ev)
			if got.state != tt.state {
				t.Errorf("state = %q, want %q (assessment %+v)", got.state, tt.state, got)
			}
			if got.err != tt.err {
				t.Errorf("err = %q, want %q", got.err, tt.err)
			}
			if got.wrongBuildByPid != tt.wrongPid {
				t.Errorf("wrongBuildByPid = %v, want %v", got.wrongBuildByPid, tt.wrongPid)
			}
			if got.documentProblem != tt.docProb {
				t.Errorf("documentProblem = %v, want %v", got.documentProblem, tt.docProb)
			}
			if got.heartbeatProblem != tt.hbProb {
				t.Errorf("heartbeatProblem = %v, want %v", got.heartbeatProblem, tt.hbProb)
			}
			if got.documentCurrent != tt.current {
				t.Errorf("documentCurrent = %v, want %v", got.documentCurrent, tt.current)
			}
		})
	}
}

// TestListenerAssessmentUnreadableEvidence pins EX-5: a document read error is
// an inspection failure only without a live same-build listener, is wedged
// when one exists, and never makes a city cleanup-eligible.
func TestListenerAssessmentUnreadableEvidence(t *testing.T) {
	t.Run("without a live listener it is an inspection failure", func(t *testing.T) {
		ev := assessBase()
		ev.DocumentErr = "listenerstate: malformed"
		got := listenerDoctorAssess(ev)
		if got.state != "" || got.err != "listenerstate: malformed" {
			t.Fatalf("assessment = %+v, want inspection failure", got)
		}
		if got.cleanup {
			t.Error("cleanup = true for an inspection failure, want false")
		}
		if fault := listenerDoctorFault(got, ev); fault != "" {
			t.Errorf("fault = %q, want empty for an inspection failure", fault)
		}
		if note := listenerDoctorNote(got, ev, nil); note != "" {
			t.Errorf("note = %q, want empty for an inspection failure", note)
		}
	})
	t.Run("a dead pid of the same build is not a live listener", func(t *testing.T) {
		ev := assessBase()
		ev.Pid = doctorDeadPid
		ev.PidBuildID = testListenerBuildID
		ev.DocumentErr = "listenerstate: malformed"
		if got := listenerDoctorAssess(ev); got.state != "" || got.err != "listenerstate: malformed" {
			t.Fatalf("assessment = %+v, want inspection failure", got)
		}
	})
	t.Run("with a live same-build listener it is wedged", func(t *testing.T) {
		ev := assessBase()
		liveSameBuild(&ev)
		ev.DocumentErr = "listenerstate: malformed"
		ev.HasHeartbeat = true
		ev.HeartbeatAge = time.Second
		got := listenerDoctorAssess(ev)
		if got.state != ListenerStateWedged || got.err != "" {
			t.Fatalf("assessment = %+v, want wedged without an inspection error", got)
		}
		if got.documentProblem != listenerDocumentUnreadable {
			t.Errorf("documentProblem = %v, want unreadable", got.documentProblem)
		}
		if got.cleanup {
			t.Error("cleanup = true for an unreadable document, want false")
		}
	})
	t.Run("a devel build with an unreadable document stays stopped and keeps sidecars", func(t *testing.T) {
		ev := assessBase()
		ev.CurrentBuildID = ""
		ev.DocumentErr = "listenerstate: malformed"
		got := listenerDoctorAssess(ev)
		if got.state != ListenerStateStopped || got.err != "" {
			t.Fatalf("assessment = %+v, want devel stopped without an inspection error", got)
		}
		if got.cleanup {
			t.Error("cleanup = true for an unreadable document, want false")
		}
	})
}

// TestListenerAssessmentCleanupEligibility pins EX-4 and EX-7 boundaries: only
// a stopped city with no verified live listener and a readable, non-fresh
// document is cleanup debris.
func TestListenerAssessmentCleanupEligibility(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*listenerEvidence)
		state   string
		cleanup bool
	}{
		{
			name:    "stopped city with no document or sidecars is debris",
			mutate:  func(ev *listenerEvidence) {},
			state:   ListenerStateStopped,
			cleanup: true,
		},
		{
			name: "stopped city with a stale document is debris",
			mutate: func(ev *listenerEvidence) {
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Hour)
			},
			state:   ListenerStateStopped,
			cleanup: true,
		},
		{
			name: "stopped city with a fresh document is not debris (EX-4)",
			mutate: func(ev *listenerEvidence) {
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
			},
			state:   ListenerStateStopped,
			cleanup: false,
		},
		{
			name: "stopped city with a dead pid and stale heartbeat is debris",
			mutate: func(ev *listenerEvidence) {
				ev.Pid = doctorDeadPid
				ev.PidBuildID = doctorOtherBuildID
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Hour
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Hour)
			},
			state:   ListenerStateStopped,
			cleanup: true,
		},
		{
			name: "evidence left after a partial cleanup is still stopped debris",
			mutate: func(ev *listenerEvidence) {
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Hour
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Hour)
			},
			state:   ListenerStateStopped,
			cleanup: true,
		},
		{
			name: "a fresh foreign document is wrong-build, not debris",
			mutate: func(ev *listenerEvidence) {
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Second)
			},
			state:   ListenerStateWrongBuild,
			cleanup: false,
		},
		{
			name: "an unreadable document is never debris",
			mutate: func(ev *listenerEvidence) {
				ev.DocumentErr = "listenerstate: malformed"
			},
			state:   "",
			cleanup: false,
		},
		{
			name: "a running listener is not debris",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateRunning,
			cleanup: false,
		},
		{
			name: "a wedged listener is not debris",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			state:   ListenerStateWedged,
			cleanup: false,
		},
		{
			name: "a live foreign-build pid is wrong-build, not debris",
			mutate: func(ev *listenerEvidence) {
				ev.Identity = true
				ev.Pid = 42
				ev.PidBuildID = doctorOtherBuildID
			},
			state:   ListenerStateWrongBuild,
			cleanup: false,
		},
		{
			name: "devel build with no document is debris",
			mutate: func(ev *listenerEvidence) {
				ev.CurrentBuildID = ""
			},
			state:   ListenerStateStopped,
			cleanup: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := assessBase()
			tt.mutate(&ev)
			got := listenerDoctorAssess(ev)
			if got.state != tt.state {
				t.Errorf("state = %q, want %q (assessment %+v)", got.state, tt.state, got)
			}
			if got.cleanup != tt.cleanup {
				t.Errorf("cleanup = %v, want %v", got.cleanup, tt.cleanup)
			}
		})
	}
}

// TestListenerAssessmentPresenceOnly pins EX-6: GC_REX_LISTENER_MAX_AGE=0
// (MaxAge <= 0) accepts a parsed same-build document regardless of age, while
// a different-build document still does not count as current; the bound
// boundaries stay inclusive at both ends.
func TestListenerAssessmentPresenceOnly(t *testing.T) {
	tests := []struct {
		name     string
		maxAge   time.Duration
		docAge   time.Duration
		docBuild string
		state    string
		docProb  listenerDocumentProblem
		current  bool
		fresh    bool
		future   bool
	}{
		{
			name:     "old same-build document counts as current with the bound disabled",
			maxAge:   0,
			docAge:   time.Hour,
			docBuild: testListenerBuildID,
			state:    ListenerStateRunning,
			current:  true,
			fresh:    false,
		},
		{
			name:     "different-build document does not count as current with the bound disabled",
			maxAge:   0,
			docAge:   time.Hour,
			docBuild: doctorOtherBuildID,
			state:    ListenerStateWedged,
			docProb:  listenerDocumentForeignBuild,
			current:  false,
			fresh:    false,
		},
		{
			name:     "old same-build document leaves a stopped city cleanup-eligible",
			maxAge:   0,
			docAge:   time.Hour,
			docBuild: testListenerBuildID,
			state:    ListenerStateStopped,
			current:  true,
			fresh:    false,
		},
		{
			name:     "document exactly at the bound is current",
			maxAge:   listenerstate.DefaultMaxAge,
			docAge:   listenerstate.DefaultMaxAge,
			docBuild: testListenerBuildID,
			state:    ListenerStateRunning,
			current:  true,
			fresh:    true,
		},
		{
			name:     "document one nanosecond beyond the bound is stale",
			maxAge:   listenerstate.DefaultMaxAge,
			docAge:   listenerstate.DefaultMaxAge + time.Nanosecond,
			docBuild: testListenerBuildID,
			state:    ListenerStateWedged,
			docProb:  listenerDocumentStale,
			current:  false,
			fresh:    false,
		},
		{
			name:     "future document exactly at the bound is current",
			maxAge:   listenerstate.DefaultMaxAge,
			docAge:   -listenerstate.DefaultMaxAge,
			docBuild: testListenerBuildID,
			state:    ListenerStateRunning,
			current:  true,
			fresh:    true,
			future:   false,
		},
		{
			name:     "future document one nanosecond beyond the bound is future-dated",
			maxAge:   listenerstate.DefaultMaxAge,
			docAge:   -listenerstate.DefaultMaxAge - time.Nanosecond,
			docBuild: testListenerBuildID,
			state:    ListenerStateWedged,
			docProb:  listenerDocumentFutureDated,
			current:  false,
			fresh:    false,
			future:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := assessBase()
			ev.MaxAge = tt.maxAge
			ev.Document = true
			ev.DocumentState = assessDocument(tt.docBuild, tt.docAge)
			if tt.state == ListenerStateRunning || (tt.state == ListenerStateWedged && tt.docProb != listenerDocumentMissing) {
				liveSameBuild(&ev)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			}
			got := listenerDoctorAssess(ev)
			if got.state != tt.state {
				t.Errorf("state = %q, want %q (assessment %+v)", got.state, tt.state, got)
			}
			if got.documentProblem != tt.docProb {
				t.Errorf("documentProblem = %v, want %v", got.documentProblem, tt.docProb)
			}
			if got.documentCurrent != tt.current {
				t.Errorf("documentCurrent = %v, want %v", got.documentCurrent, tt.current)
			}
			if got.documentFresh != tt.fresh {
				t.Errorf("documentFresh = %v, want %v", got.documentFresh, tt.fresh)
			}
			if got.futureDated != tt.future {
				t.Errorf("futureDated = %v, want %v", got.futureDated, tt.future)
			}
		})
	}
}

// TestListenerAssessmentRendering pins the operator text exactly as it read
// before the assessment existed. Fault and note rendering consume the
// assessment result plus the collected evidence and keep every clause and
// separator unchanged.
func TestListenerAssessmentRendering(t *testing.T) {
	faultCases := []struct {
		name   string
		mutate func(*listenerEvidence)
		fault  string
	}{
		{
			name: "wrong-build pid names the pid and the two builds",
			mutate: func(ev *listenerEvidence) {
				ev.Identity = true
				ev.Pid = 42
				ev.PidBuildID = doctorOtherBuildID
			},
			fault: `listener pid 42 records build "2026.12.02+abc1234", the current build is "2026.12.02+669e4ae"`,
		},
		{
			name: "wrong-build fresh document names the document and the two builds",
			mutate: func(ev *listenerEvidence) {
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Second)
			},
			fault: `the fresh document records build "2026.12.02+abc1234", the current build is "2026.12.02+669e4ae"`,
		},
		{
			name: "wedged stale document and missing heartbeat",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, 10*time.Second)
			},
			fault: "pid 42 is a live listener of this build but the document is 10s old, older than max_age 3s; the heartbeat is missing",
		},
		{
			name: "wedged unreadable document and stale heartbeat",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.DocumentErr = "listenerstate: malformed"
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Hour
			},
			fault: "pid 42 is a live listener of this build but the document is unreadable: listenerstate: malformed; the heartbeat is 1h0m0s old, older than stale_after 10m0s",
		},
		{
			name: "wedged future-dated document and stale heartbeat",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, -10*time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Hour
			},
			fault: "pid 42 is a live listener of this build but the document is future-dated by 10s; the heartbeat is 1h0m0s old, older than stale_after 10m0s",
		},
		{
			name: "wedged stale foreign document",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, 10*time.Second)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			fault: `pid 42 is a live listener of this build but the document build "2026.12.02+abc1234" does not match the current build "2026.12.02+669e4ae"`,
		},
		{
			name: "wedged missing document",
			mutate: func(ev *listenerEvidence) {
				liveSameBuild(ev)
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Second
			},
			fault: "pid 42 is a live listener of this build but no state document has been published",
		},
	}
	for _, tt := range faultCases {
		t.Run(tt.name, func(t *testing.T) {
			ev := assessBase()
			tt.mutate(&ev)
			got := listenerDoctorFault(listenerDoctorAssess(ev), ev)
			if got != tt.fault {
				t.Errorf("fault = %q, want %q", got, tt.fault)
			}
		})
	}

	noteCases := []struct {
		name   string
		mutate func(*listenerEvidence)
		ageErr error
		note   string
	}{
		{
			name:   "stopped city that never needed a listener",
			mutate: func(ev *listenerEvidence) {},
			note:   "no document, no heartbeat: listener not needed yet",
		},
		{
			name: "heartbeat without a pid record is debris",
			mutate: func(ev *listenerEvidence) {
				ev.HasHeartbeat = true
				ev.HeartbeatAge = time.Hour
			},
			note: "heartbeat exists but no listener pid is recorded",
		},
		{
			name: "dead pid record is named",
			mutate: func(ev *listenerEvidence) {
				ev.Pid = doctorDeadPid
				ev.PidBuildID = doctorOtherBuildID
				ev.Document = true
				ev.DocumentState = assessDocument(doctorOtherBuildID, time.Hour)
			},
			note: "pid record names pid 4194304, which is not a live listener of this build",
		},
		{
			name: "fresh document with a gone writer adds the gone-writer note",
			mutate: func(ev *listenerEvidence) {
				ev.Pid = doctorDeadPid
				ev.PidBuildID = testListenerBuildID
				ev.Document = true
				ev.DocumentState = assessDocument(testListenerBuildID, time.Second)
			},
			note: "pid record names pid 4194304, which is not a live listener of this build; the last document is fresh but its writer is gone",
		},
		{
			name: "devel build is not applicable",
			mutate: func(ev *listenerEvidence) {
				ev.CurrentBuildID = ""
			},
			note: "provider has no build identity; the listener is not applicable",
		},
		{
			name:   "invalid max age is reported with the default",
			mutate: func(ev *listenerEvidence) {},
			ageErr: errors.New("bad"),
			note:   "invalid GC_REX_LISTENER_MAX_AGE (bad): using the default 3s; no document, no heartbeat: listener not needed yet",
		},
	}
	for _, tt := range noteCases {
		t.Run(tt.name, func(t *testing.T) {
			ev := assessBase()
			tt.mutate(&ev)
			got := listenerDoctorNote(listenerDoctorAssess(ev), ev, tt.ageErr)
			if got != tt.note {
				t.Errorf("note = %q, want %q", got, tt.note)
			}
		})
	}
}
