package provider

import (
	"testing"
	"time"
)

// TestStartupDialogClearWaitSchedulesTheDeadlinePollImmediately pins the clear
// wait's schedule at the end of the window. A poll whose read returned before
// the deadline can reach the timer computation after it (a stall between the
// read's return and that computation). That computation must then wait zero,
// not a full poll interval: every poll reads the screen before it takes the
// time (REQ-002, REQ-003), so the immediate poll is the deadline poll and ends
// the wait on its own read time, delivering a pane that cleared inside the
// window. A full interval instead starts that poll after the hard stop, whose
// expired context turns the same cleared pane into dialog-unresolved
// (REQ-004).
func TestStartupDialogClearWaitSchedulesTheDeadlinePollImmediately(t *testing.T) {
	const poll = 40 * time.Millisecond
	deadline := time.Unix(1700000000, 0)
	w := &startupDialogWatch{poll: poll, seen: true, deadline: deadline}

	for _, tc := range []struct {
		name string
		now  time.Time
		want time.Duration
	}{
		{"well before the deadline", deadline.Add(-time.Second), poll},
		{"inside the last interval", deadline.Add(-10 * time.Millisecond), 10 * time.Millisecond},
		{"exactly at the deadline", deadline, 0},
		{"after the deadline", deadline.Add(time.Millisecond), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := w.nextClearPoll(tc.now); got != tc.want {
				t.Errorf("nextClearPoll(%v) = %v, want %v", tc.now.Sub(deadline), got, tc.want)
			}
		})
	}
}

// TestStartupDialogClearWaitNeverSpinsOnAnUnseenWatch pins the guard that keeps
// a zero deadline from becoming a zero wait: a watch that never saw a dialog
// has no deadline to bound a poll count, so it keeps the full interval.
func TestStartupDialogClearWaitNeverSpinsOnAnUnseenWatch(t *testing.T) {
	const poll = 40 * time.Millisecond
	w := &startupDialogWatch{poll: poll}
	if got := w.nextClearPoll(time.Unix(1700000000, 0)); got != poll {
		t.Errorf("nextClearPoll on an unseen watch = %v, want the full interval %v", got, poll)
	}
}
