package provider

import "testing"

// TestLabelGrammarRoundTrip is the one table that proves label.go owns every
// grammar the pack has written: each historical spelling is parsed, rendered
// back under the grammar it was parsed under, and parsed again. A shape that
// stops parsing, or renders into a different shape, fails here even when no
// caller happens to exercise it.
func TestLabelGrammarRoundTrip(t *testing.T) {
	cases := []struct {
		id       string
		kind     labelKind
		grammar  labelGrammar
		in       string
		wantRoot string // the rendering of the parsed label, before the second parse
	}{
		// Session grammar.
		{"session tagged", labelSession, grammarTagged, "[city] alpha", "[city] alpha"},
		{"session legacy", labelSession, grammarTagCity, "gc:alpha", "gc:alpha"},

		// Tab grammar.
		{"tab rig tagged", labelTab, grammarTagged, "[rig] ops", "[rig] ops"},
		{"tab town tagged", labelTab, grammarTagged, "[city] acme", "[city] acme"},
		{"tab town fallback", labelTab, grammarTagged, "[city] Gas City", "[city] Gas City"},
		{"tab legacy rig", labelTab, grammarTagRig, "Rig: ops", "Rig: ops"},
		{"tab legacy town", labelTab, grammarTagBare, legacyTownTab, legacyTownTab},
		{"tab bare pin", labelTab, grammarTagBare, "acme", "acme"},
		{"tab bare rig", labelTab, grammarTagBare, "ops", "ops"},

		// Pane grammar.
		{"pane tagged long", labelPane, grammarTagged, "[worker] (acme--worker)", "[worker] (acme--worker)"},
		{"pane tagged pool", labelPane, grammarTagged, "[worker] (#mc-wisp-kvqib) #01a1", "[worker] (#mc-wisp-kvqib) #01a1"},
		{"pane tagged town", labelPane, grammarTagged, "[mayor] (mayor)", "[mayor] (mayor)"},
		{"pane tagged escaped", labelPane, grammarTagged, `[worker] (\#seat)`, `[worker] (\#seat)`},
		{"pane untagged", labelPane, grammarTagPane, "worker (acme--worker)", "worker (acme--worker)"},
		{"pane untagged id", labelPane, grammarTagPane, "worker (acme--worker) #01a1", "worker (acme--worker) #01a1"},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			first, ok := parseLabel(tc.kind, tc.in)
			if !ok {
				t.Fatalf("parseLabel(%d, %q) failed; the shape must stay readable", tc.kind, tc.in)
			}
			if first.Grammar != tc.grammar {
				t.Fatalf("parseLabel(%q) grammar = %d, want %d", tc.in, first.Grammar, tc.grammar)
			}
			root := renderLabel(first)
			if root != tc.wantRoot {
				t.Fatalf("renderLabel(parseLabel(%q)) = %q, want %q", tc.in, root, tc.wantRoot)
			}
			second, ok := parseLabel(tc.kind, root)
			if !ok {
				t.Fatalf("re-parse of %q failed", root)
			}
			if got := renderLabel(second); got != root {
				t.Fatalf("round trip is not stable: %q -> %q", root, got)
			}
		})
	}
}

// TestLabelGrammarRejectsOtherKinds proves a label of one level never parses as
// another: the module records the level, it never guesses one.
func TestLabelGrammarRejectsOtherKinds(t *testing.T) {
	cases := []struct {
		kind labelKind
		in   string
	}{
		{labelSession, "[rig] ops"},
		{labelSession, "mayor"},
		{labelTab, "[gc] alpha"},
		{labelTab, ""},
		{labelPane, "[rig] ops"},
		{labelPane, "mayor"}, // a bare agent names no session by grammar
	}
	for _, tc := range cases {
		if l, ok := parseLabel(tc.kind, tc.in); ok {
			t.Errorf("parseLabel(%d, %q) = %+v, want no match", tc.kind, tc.in, l)
		}
	}
}

// TestLabelSameLabel proves the folding rule: the legacy and tagged spellings of
// one city are the same session, while two different values are not.
func TestLabelSameLabel(t *testing.T) {
	if !sameLabel(labelSession, "[city] alpha", "gc:alpha") {
		t.Error("sameLabel did not fold the legacy session spelling")
	}
	if sameLabel(labelSession, "[city] alpha", "gc:beta") {
		t.Error("sameLabel folded two cities")
	}
	if !sameLabel(labelTab, "[rig] ops", "Rig: ops") {
		t.Error("sameLabel did not fold the legacy rig tab spelling")
	}
}

// TestLabelStoredTab pins the canonical tab label the migration derives from
// every stored spelling. It replaces the per-file pretagTabLabel cases: the
// rendering now lives in the label module.
func TestLabelStoredTab(t *testing.T) {
	cases := []struct {
		name   SessionName
		stored string
		town   string
		want   string
	}{
		{"acme--worker", "", "acme", "[rig] acme"},
		{"acme--worker", "[rig] acme", "acme", "[rig] acme"},
		{"acme--worker", "Rig: acme", "acme", "[rig] acme"},
		{"acme--worker", "acme", "acme", "[rig] acme"},
		{"mayor", "acme", "acme", "[city] acme"},
		{"mayor", "Shady_Sands", "default", "[city] Shady_Sands"},
		{"mayor", legacyTownTab, "acme", "[city] acme"},
		{"mayor", "", "", "[city] Gas City"},
	}
	for _, tc := range cases {
		if got := tabFromStored(tc.name, tc.stored, tc.town); got != tc.want {
			t.Errorf("tabFromStored(%q, %q, %q) = %q, want %q", tc.name, tc.stored, tc.town, got, tc.want)
		}
	}
}

// TestLabelStoredPane pins the tagged form the migration derives from an
// untagged pane label, and the labels it leaves alone.
func TestLabelStoredPane(t *testing.T) {
	cases := []struct {
		stored string
		want   string
	}{
		{"worker (acme--worker)", "[worker] (acme--worker)"},
		{"worker (#mc-wisp-kvqib) #01a1", "[worker] (#mc-wisp-kvqib) #01a1"},
		{"[worker] (acme--worker)", ""},
		{"worker", ""},
		{"", ""},
	}
	for _, tc := range cases {
		got, ok := paneFromStored(tc.stored)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("paneFromStored(%q) = %q,%v, want %q", tc.stored, got, ok, tc.want)
		}
	}
}
