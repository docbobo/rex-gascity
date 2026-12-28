package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
)

func TestSplitLaunchFreshCollisionAndReplacement(t *testing.T) {
	h, _ := newHarness(t)
	const cfg = `{"command":"sleep 300","fresh_only":true,"env":{"GC_SESSION_ID":"one","GC_INSTANCE_TOKEN":"t1","GC_RUNTIME_EPOCH":"3","GC_CONTINUATION_EPOCH":"4"}}`
	h.must(cfg, "provision", dog)
	h.must(cfg, "launch", dog)
	for _, op := range []string{"provision", "launch"} {
		assertFailure(t, h.run(cfg, op, dog), exitFreshCollision)
	}
	if got := h.must("", "get-meta", dog, "GC_SESSION_ID").stdout; got != "one" {
		t.Fatalf("fresh collision changed identity: %q", got)
	}
	h.must(`{"command":"sleep 301","env":{"GC_SESSION_ID":"two","GC_RUNTIME_EPOCH":"","GC_CONTINUATION_EPOCH":"5"},"pre_start":["exit 1"]}`, "launch", dog)
	for key, want := range map[string]string{"GC_INSTANCE_TOKEN": "t1", "GC_RUNTIME_EPOCH": "3", "GC_CONTINUATION_EPOCH": "5"} {
		if got := h.must("", "get-meta", dog, key).stdout; got != want {
			t.Errorf("warm %s = %q, want %q", key, got, want)
		}
	}
	if got := h.must("", "get-meta", dog, "GC_SESSION_ID").stdout; got != "two" {
		t.Fatalf("relaunch identity: %q", got)
	}
}

// Model the controller's boundary: launch must return without sending the
// seed, even if a caller mistakenly includes it. Only a later nudge owns it.
func TestSplitLaunchLeavesFirstTurnToController(t *testing.T) {
	h, fake := newHarness(t)
	dir := t.TempDir()
	cfg := fmt.Sprintf(`{"command":"sleep 300","work_dir":%q,"pre_start":["printf prepare >> steps"],"session_setup":["printf setup >> steps"],"nudge":"first turn","fresh_only":true}`, dir)
	fake.Formats = map[rex.BlockID]string{"block:dog-1": "Accessing workspace:\n❯ No, exit\n  Yes, I trust this folder"}
	h.must(cfg, "provision", dog)
	if got := h.must("", "is-running", dog).stdout; got != "false\n" {
		t.Fatalf("running before launch: %q", got)
	}
	h.must(cfg, "launch", dog)
	if got := h.must("", "is-running", dog).stdout; got != "true\n" {
		t.Fatalf("not running after launch: %q", got)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "steps")); err != nil || string(got) != "preparesetup" {
		t.Fatalf("hook order: %q, %v", got, err)
	}
	if len(fake.SentKeys) != 0 {
		t.Fatal("launch typed into onboarding")
	}
	for _, call := range fake.BlockCalls {
		if call.Op == "write" {
			t.Fatal("launch wrote the first turn")
		}
	}
	fake.Formats["block:dog-1"] = "❯ "
	h.must("first turn", "nudge", dog)
	writes := 0
	for _, call := range fake.BlockCalls {
		if call.Op == "write" && call.Text == "first turn" {
			writes++
		}
	}
	if writes != 1 || len(fake.SentKeys) != 1 {
		t.Fatalf("writes=%d, keys=%v, calls=%v", writes, fake.SentKeys, fake.BlockCalls)
	}
}
