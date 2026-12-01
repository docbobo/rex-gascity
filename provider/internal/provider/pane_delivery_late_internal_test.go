package provider

import "testing"

// TestCarryLateStatusIntoReportLimitsToStatusOnly pins the scope of the late
// turn's report copy. A status-only late turn has a record that describes the
// turn, so its state and kind replace the idle report the confirmation poll
// left behind. A screen-only late turn has no such record: the snapshot is
// empty, and copying it would clear the report's state.
func TestCarryLateStatusIntoReportLimitsToStatusOnly(t *testing.T) {
	snap := programStatusSnapshot{Present: true, State: "blocked", Kind: "permission"}

	report := NudgeReport{Delivered: true, State: "idle"}
	carryLateStatusIntoReport(&report, snap, false)
	if report.State != "idle" || report.Kind != "" {
		t.Errorf("screen-only late turn copied (%q, %q), want the report's (%q, %q): only a status record describes the turn", report.State, report.Kind, "idle", "")
	}

	report = NudgeReport{Delivered: true, State: "idle"}
	carryLateStatusIntoReport(&report, snap, true)
	if report.State != "blocked" || report.Kind != "permission" {
		t.Errorf("status-only late turn copied (%q, %q), want (%q, %q): the record is the turn's only description", report.State, report.Kind, "blocked", "permission")
	}
	if !report.Delivered {
		t.Error("delivery field changed, want it untouched")
	}
}
