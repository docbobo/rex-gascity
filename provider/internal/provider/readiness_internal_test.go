package provider

import "testing"

// TestComposerDraftRest covers REQ-001 and the fixture list in REQ-009: the
// bottom-most prompt row is the live composer, a numbered-menu cursor is not,
// and NBSP or one box border is skipped exactly as promptRest does.
func TestComposerDraftRest(t *testing.T) {
	cases := []struct {
		name   string
		screen string
		want   string
		ok     bool
	}{
		{name: "bare glyph", screen: "done\n❯ ", want: "", ok: true},
		{name: "single-line draft", screen: "❯ half a sentence", want: "half a sentence", ok: true},
		{name: "multiline draft", screen: "❯ first line\nsecond line", want: "first line", ok: true},
		{name: "transcript above the composer", screen: "assistant: hi\n❯ my draft", want: "my draft", ok: true},
		{name: "bottom-most row wins", screen: "❯ old\nnew output\n› live", want: "live", ok: true},
		{name: "numbered menu cursor", screen: "❯ 1. Trust this folder?\n  2. No, exit", ok: false},
		{name: "nbsp prefix", screen: "\u00a0❯ draft", want: "draft", ok: true},
		{name: "box border", screen: "│ > draft", want: "draft", ok: true},
		{name: "no prompt", screen: "plain output only", ok: false},
		{name: "empty screen", screen: "", ok: false},
		{name: "second glyph", screen: "> other", want: "other", ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := composerDraftRest(tc.screen)
			if ok != tc.ok || got != tc.want {
				t.Errorf("composerDraftRest(%q) = %q, %v; want %q, %v", tc.screen, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestScreenHasPromptPrefixUnchanged pins that the existing ready-prompt answer
// keeps its results after the probe shares its scanner (REQ-010).
func TestScreenHasPromptPrefixUnchanged(t *testing.T) {
	cases := []struct {
		screen, prefix string
		want           bool
	}{
		{"❯ ", "❯ ", true},
		{"❯ draft", "❯ ", true},
		{"❯ 1. Yes\n  2. No", "❯ ", false},
		{"plain", "❯ ", false},
		{"", "❯ ", false},
		{"❯ ", "", false},
	}
	for _, tc := range cases {
		if got := screenHasPromptPrefix(tc.screen, tc.prefix); got != tc.want {
			t.Errorf("screenHasPromptPrefix(%q, %q) = %v, want %v", tc.screen, tc.prefix, got, tc.want)
		}
	}
}
