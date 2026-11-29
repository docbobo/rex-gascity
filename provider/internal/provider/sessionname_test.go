package provider

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSessionName(t *testing.T) {
	tests := []struct {
		name  string
		rig   string
		agent string
		town  bool
	}{
		{"Indigo--dog-1", "Indigo", "dog-1", false},
		{"mayor", "", "mayor", true},
		{"a--b--c", "a", "b--c", false},
		{"__town--mayor", "__town", "mayor", false},
		// Empty is town-level with an empty agent; callers must not pass it.
		{"", "", "", true},
	}
	for _, tt := range tests {
		n := SessionName(tt.name)
		if n.Rig() != tt.rig || n.Agent() != tt.agent || n.IsTown() != tt.town {
			t.Errorf("%q: got rig=%q agent=%q town=%v, want %q %q %v",
				tt.name, n.Rig(), n.Agent(), n.IsTown(), tt.rig, tt.agent, tt.town)
		}
		if n.String() != tt.name {
			t.Errorf("%q: String() = %q", tt.name, n.String())
		}
		if n.PaneLabel() != tt.agent {
			t.Errorf("%q: pane=%q, want %q", tt.name, n.PaneLabel(), tt.agent)
		}
	}
}

func TestTabLabel(t *testing.T) {
	town := SessionName("mayor")
	rig := SessionName("Indigo--dog-1")
	long := strings.Repeat("é", maxRexLabel+10)
	longRig := strings.Repeat("é", maxRexLabel+10)
	tests := []struct {
		desc string
		name SessionName
		env  map[string]string
		town string
		want string
	}{
		{"pin names the town tab", town, nil, townTabName("my-city"), "[city] my-city"},
		{"no pin falls back", town, nil, townTabName(""), "[city] Gas City"},
		{"pin default is not special", town, nil, townTabName("default"), "[city] default"},
		{"rig from GC_RIG", rig, map[string]string{"GC_RIG": "Other"}, townTabName("my-city"), "[rig] Other"},
		{"rig from name split", rig, nil, townTabName("my-city"), "[rig] Indigo"},
		{"GC_RIG on a town name groups by rig", town, map[string]string{"GC_RIG": "Other"}, townTabName("my-city"), "[rig] Other"},
		{"over-long pin clamps", town, nil, townTabName(long), string([]rune("[city] " + long)[:maxRexLabel-1]) + "…"},
		{"over-long rig keeps prefix", rig, map[string]string{"GC_RIG": longRig}, "", "[rig] " + string([]rune(longRig)[:maxRexLabel-7]) + "…"},
	}
	for _, tt := range tests {
		got := tabLabel(tt.name, tt.env, tt.town)
		if got != tt.want {
			t.Errorf("%s: tabLabel = %q, want %q", tt.desc, got, tt.want)
		}
		if n := utf8.RuneCountInString(got); n > maxRexLabel {
			t.Errorf("%s: tabLabel has %d runes, want <= %d", tt.desc, n, maxRexLabel)
		}
		if !utf8.ValidString(got) {
			t.Errorf("%s: tabLabel %q is not valid UTF-8", tt.desc, got)
		}
	}
}

func TestClampRexLabel(t *testing.T) {
	short := strings.Repeat("a", maxRexLabel)
	if got := clampRexLabel(short); got != short {
		t.Errorf("clampRexLabel(128) changed a label at the limit")
	}
	long := short + "bc"
	got := clampRexLabel(long)
	if n := utf8.RuneCountInString(got); n != maxRexLabel {
		t.Errorf("clampRexLabel over-long = %d runes, want %d", n, maxRexLabel)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("clampRexLabel over-long = %q, want a trailing ellipsis", got)
	}
	multi := strings.Repeat("é", maxRexLabel) + "é"
	got = clampRexLabel(multi)
	if !utf8.ValidString(got) {
		t.Errorf("clampRexLabel split a UTF-8 sequence: %q", got)
	}
	if n := utf8.RuneCountInString(got); n != maxRexLabel {
		t.Errorf("clampRexLabel multi-byte = %d runes, want %d", n, maxRexLabel)
	}
}

func TestRexSessionLabel(t *testing.T) {
	if got := rexSessionLabel("paris"); got != "[city] paris" {
		t.Errorf("rexSessionLabel = %q, want %q", got, "[city] paris")
	}
}

// TestRexSessionLabelLongCitiesStayDistinct pins the identity guarantee for the
// canonical session label: the city part is never truncated. Two city names
// longer than the old clamp budget that share a prefix must not fold into one
// Rex session, which SessionLabels would do if their labels were equal.
func TestRexSessionLabelLongCitiesStayDistinct(t *testing.T) {
	prefix := strings.Repeat("c", 120)
	a, b := rexSessionLabel(prefix+"-a"), rexSessionLabel(prefix+"-b")
	if a == b {
		t.Fatalf("distinct cities share label %q", a)
	}
	if !strings.HasSuffix(a, "-a") || !strings.HasSuffix(b, "-b") {
		t.Fatalf("labels lost the city tail: %q, %q", a, b)
	}
	labels := SessionLabels([]string{prefix + "-a", prefix + "-b"})
	if len(labels) != 2 {
		t.Fatalf("SessionLabels dropped a city: %v", labels)
	}
}

// TestSessionLabelsCanonicalOnly pins the accepted set and its order: each
// city contributes its canonical "[city] X" label once. The set is
// deduplicated in order.
func TestSessionLabelsCanonicalOnly(t *testing.T) {
	labels := SessionLabels([]string{"Shady_Sands", "Shady_Sands", "other"})
	want := []string{"[city] Shady_Sands", "[city] other"}
	if len(labels) != len(want) {
		t.Fatalf("SessionLabels = %v, want %v", labels, want)
	}
	for i := range want {
		if labels[i] != want[i] {
			t.Fatalf("SessionLabels = %v, want %v", labels, want)
		}
	}
	if got := SessionLabels([]string{"a"})[0]; got != "[city] a" {
		t.Errorf("canonical label = %q, want %q", got, "[city] a")
	}
}

// TestSessionLabelsExcludeLegacySessionLabel pins one grammar for session
// labels: SessionLabels accepts only the canonical "[city] <city>" label. A
// pre-tag "gc:<city>" label names a different object after ADR-0022, so it is
// not an alias and must not be accepted.
func TestSessionLabelsExcludeLegacySessionLabel(t *testing.T) {
	labels := SessionLabels([]string{"mycity"})
	want := []string{"[city] mycity"}
	if len(labels) != len(want) || labels[0] != want[0] {
		t.Fatalf("SessionLabels = %v, want %v", labels, want)
	}
	for _, label := range labels {
		if strings.HasPrefix(label, "gc:") {
			t.Errorf("SessionLabels accepted the pre-tag label %q", label)
		}
	}
}
