package provider

import "strings"

// This file is the one place that states the label grammar: a bracketed kind
// tag, then the name, and for a pane a parenthesised identity plus a
// display-only "#<session id>" tail. It is the label module: renderLabel and
// parseLabel render and read a session, tab or pane Rex label under every
// grammar the pack has written, with the grammar as an input to the same
// functions. The live resolver and the migration reader both call them, so
// "what did the old build write" is a parameter, not a second implementation.
//
// A pane label is read by identityMatch, so the pane grammar has one writer
// (newPaneParts) and one reader (splitPaneLabel) here as well.
const (
	labelCity = "city"
	labelRig  = "rig"

	labelTagOpen    = "["
	labelTagClose   = "] "
	labelTailSep    = " #"
	labelSuffixOpen = " ("
	labelSuffixEnd  = ")"

	// legacyRigTabPrefix is the rig tab prefix providers before the bracketed
	// tags wrote: "Rig: <rig>". Nothing new is written with it; it is the
	// compatibility rung a window started by an older build still carries.
	legacyRigTabPrefix = "Rig: "

	// paneSuffixEscape marks a suffix that begins with the pool marker but is a
	// complete session name, not a pool identity: "(\#seat)" names the session
	// "#seat", while "(#seat)" names the pool seat Sanitize(agent)+"-seat".
	// The writer puts one escape in front of a name that starts with the pool
	// marker or with the escape itself, and the reader strips exactly one, so
	// every suffix decodes to one session.
	paneSuffixEscape = `\`

	// townTabFallback labels the town tab when the process has no city pin.
	townTabFallback = "Gas City"

	// legacyTownTab is the tab label town-level sessions had before GCREX-72.
	legacyTownTab = "__town"
)

// labelKind names the Rex level a label names.
type labelKind int

const (
	labelSession labelKind = iota + 1
	labelTab
	labelPane
)

// labelGrammar names one spelling the pack has written, in the order
// renderLabel can be asked for them. A grammar that cannot name a kind is
// never produced for it: a session has no bare or pane spelling, a tab has no
// "gc:" spelling, and a pane has no city, rig or bare spelling.
type labelGrammar int

const (
	grammarTagged  labelGrammar = iota + 1 // "[city] c", "[rig] r", "[agent] (id)"
	grammarTagCity                         // "gc:<city>"
	grammarTagRig                          // "Rig: <rig>"
	grammarTagBare                         // "__town", the bare pin, the bare rig
	grammarTagPane                         // "<agent> (<identity>)", untagged
)

// label is one Rex label, parsed. Only the fields its Kind uses are set: City
// for a session, Rig or Pin for a tab (Pin is the town name, and legacyTownTab
// is the pre-change town marker), and Agent, Suffix, ID and Tagged for a pane.
// Suffix is the parenthesised identity verbatim; ID is the display-only
// "#<session id>" tail and never an identity.
type label struct {
	Kind    labelKind
	Grammar labelGrammar
	City    string
	Rig     string
	Pin     string
	Agent   string
	Suffix  string
	ID      string
	Tagged  bool
}

// renderLabel writes l under l.Grammar. Clamping is per kind: a session label
// is never clamped (a cut city would fold two cities into one session), a tab
// is clamped to maxRexLabel, and a pane keeps its own shortening ladder in the
// writer that fits it.
func renderLabel(l label) string {
	switch l.Kind {
	case labelSession:
		if l.Grammar == grammarTagCity {
			return "gc:" + l.City
		}
		return taggedLabel(labelCity, l.City)
	case labelTab:
		return renderTabLabel(l)
	case labelPane:
		return renderPaneLabel(l)
	}
	return ""
}

// renderTabLabel writes a tab label. A tagged town tab names the pin under the
// city tag; a tagged rig tab names the rig under the rig tag; the pre-tag "Rig:"
// and bare shapes are the compatibility rungs resolution and the migration
// still accept. The two tagged shapes clamp; the bare shapes are the stored
// spelling verbatim.
func renderTabLabel(l label) string {
	switch l.Grammar {
	case grammarTagRig:
		return clampRexLabel(legacyRigTabPrefix + l.Rig)
	case grammarTagBare:
		if l.Pin != "" {
			return l.Pin
		}
		return l.Rig
	}
	if l.Pin != "" {
		return clampRexLabel(taggedLabel(labelCity, l.Pin))
	}
	return clampRexLabel(taggedLabel(labelRig, l.Rig))
}

// renderPaneLabel writes a pane label. The tagged grammar is only rendered
// when the agent is readable; an unreadable or blank agent falls back to the
// untagged legacy shape exactly as newPaneParts does.
func renderPaneLabel(l label) string {
	p := paneParts{agent: l.Agent, suffix: l.Suffix, id: l.ID, tagged: l.Tagged}
	switch l.Grammar {
	case grammarTagPane:
		p.tagged = false
	case grammarTagged:
		p.tagged = newPaneParts(l.Agent, l.Suffix, l.ID).tagged
	}
	return p.String()
}

// parseLabel reads s as a label of kind, trying every grammar the pack has
// written for that kind and recording which one matched. It never guesses a
// level: a "[rig] x" is not a session, and a label of one kind never parses as
// another.
func parseLabel(kind labelKind, s string) (label, bool) {
	var order []labelGrammar
	switch kind {
	case labelSession:
		order = []labelGrammar{grammarTagged, grammarTagCity}
	case labelTab:
		order = []labelGrammar{grammarTagged, grammarTagRig, grammarTagBare}
	case labelPane:
		order = []labelGrammar{grammarTagged, grammarTagPane}
	default:
		return label{}, false
	}
	for _, g := range order {
		if l, ok := parseLabelGrammar(kind, g, s); ok {
			return l, true
		}
	}
	return label{}, false
}

// parseLabelGrammar reads s under exactly one grammar. The migration reader
// uses it so "what did the old build write" is a parameter, not a memory.
func parseLabelGrammar(kind labelKind, g labelGrammar, s string) (label, bool) {
	switch kind {
	case labelSession:
		switch g {
		case grammarTagged:
			if rest, ok := strings.CutPrefix(s, labelTagOpen+labelCity+labelTagClose); ok {
				return label{Kind: kind, Grammar: g, City: rest, Tagged: true}, true
			}
		case grammarTagCity:
			if rest, ok := strings.CutPrefix(s, "gc:"); ok {
				return label{Kind: kind, Grammar: g, City: rest}, true
			}
		}
	case labelTab:
		switch g {
		case grammarTagged:
			if rest, ok := strings.CutPrefix(s, labelTagOpen+labelRig+labelTagClose); ok {
				return label{Kind: kind, Grammar: g, Rig: rest, Tagged: true}, true
			}
			if rest, ok := strings.CutPrefix(s, labelTagOpen+labelCity+labelTagClose); ok {
				return label{Kind: kind, Grammar: g, Pin: rest, Tagged: true}, true
			}
		case grammarTagRig:
			if rest, ok := strings.CutPrefix(s, legacyRigTabPrefix); ok {
				return label{Kind: kind, Grammar: g, Rig: rest}, true
			}
		case grammarTagBare:
			if s == legacyTownTab {
				return label{Kind: kind, Grammar: g, Pin: s}, true
			}
			// A bare spelling names a town or a rig only together with the name
			// shape; the grammar records it and the caller applies that rule.
			if s != "" && !strings.HasPrefix(s, labelTagOpen) {
				return label{Kind: kind, Grammar: g, Pin: s}, true
			}
		}
	case labelPane:
		p, ok := splitPaneLabel(s)
		if !ok {
			return label{}, false
		}
		got := grammarTagPane
		if p.tagged {
			got = grammarTagged
		}
		if got != g {
			return label{}, false
		}
		return label{Kind: kind, Grammar: got, Agent: p.agent, Suffix: p.suffix, ID: p.id, Tagged: p.tagged}, true
	}
	return label{}, false
}

// sameLabel reports whether two spellings name the same object: "[city] c"
// and "gc:c" are one city's session label, so a record written under one still
// settles a view that carries the other.
func sameLabel(kind labelKind, a, b string) bool {
	if a == b {
		return true
	}
	la, oka := parseLabel(kind, a)
	lb, okb := parseLabel(kind, b)
	if !oka || !okb {
		return false
	}
	switch kind {
	case labelSession:
		return la.City == lb.City
	case labelTab:
		if la.Pin != "" || lb.Pin != "" {
			return la.Pin == lb.Pin
		}
		return la.Rig == lb.Rig
	case labelPane:
		// The "#<id>" tail is display-only and never an identity.
		return la.Agent == lb.Agent && la.Suffix == lb.Suffix
	}
	return false
}

// tabFromStored renders the canonical tab label for a record's stored (or live)
// label. A tagged label is already canonical; "Rig: <rig>" and a bare rig name
// gain their tag; the pre-change town labels ("__town", the bare pin, or the
// fallback) become "[city] <town>".
func tabFromStored(name SessionName, stored, town string) string {
	if stored == "" {
		return tabLabel(name, nil, town)
	}
	if strings.HasPrefix(stored, labelTagOpen) {
		return stored
	}
	if l, ok := parseLabelGrammar(labelTab, grammarTagRig, stored); ok {
		return renderLabel(label{Kind: labelTab, Grammar: grammarTagged, Rig: l.Rig})
	}
	if stored == legacyTownTab || (name.IsTown() && stored == town) {
		return townTabLabel(town)
	}
	if name.IsTown() {
		// A town-level record's bare label is the pin itself, so it names the
		// town even when the caller is unpinned.
		return townTabLabel(stored)
	}
	return renderLabel(label{Kind: labelTab, Grammar: grammarTagged, Rig: stored})
}

// paneFromStored renders the tagged form of an untagged pane label. ok is false
// when the label is already tagged or is not a pane label this grammar wrote (a
// bare agent with no identity parenthesis).
func paneFromStored(stored string) (string, bool) {
	if stored == "" {
		return "", false
	}
	l, ok := parseLabelGrammar(labelPane, grammarTagPane, stored)
	if !ok {
		return "", false
	}
	p := newPaneParts(l.Agent, l.Suffix, l.ID)
	if !p.tagged {
		return "", false
	}
	return p.String(), true
}

// taggedLabel renders a session or tab label: "[city] Shady_Sands".
func taggedLabel(kind, name string) string { return labelTagOpen + kind + labelTagClose + name }

// paneTag renders a pane label's agent tag: "[gc.implementation-worker]".
func paneTag(agent string) string { return labelTagOpen + agent + "]" }

// tagReadable reports whether name can follow a tag without moving where the
// tag ends. The tag ends at the first labelTagClose, so a name containing it
// cannot be tagged and is rendered in the legacy untagged shape instead.
func tagReadable(name string) bool { return !strings.Contains(name, labelTagClose) }

// paneParts is a parsed pane label:
//
//	pane   := prefix labelSuffixOpen suffix labelSuffixEnd [ labelTailSep id ]
//	prefix := paneTag(agent) | agent
//
// The untagged prefix is the legacy label's bare agent. suffix is the
// parenthesised identity verbatim, so a legacy "#<bead id>" suffix keeps its
// mark. id is the display-only tail and never an identity.
type paneParts struct {
	agent  string
	suffix string
	id     string
	tagged bool
}

// newPaneParts is the only writer of paneParts. It derives the form from the
// agent, so a tagged pane whose tag the reader would misplace cannot be
// constructed: an unreadable or blank agent falls back to the legacy shape.
func newPaneParts(agent, suffix, id string) paneParts {
	return paneParts{
		agent:  agent,
		suffix: suffix,
		id:     id,
		tagged: agent != "" && tagReadable(agent),
	}
}

// String renders the label the parts describe.
func (p paneParts) String() string {
	var sb strings.Builder
	if p.tagged {
		sb.WriteString(paneTag(p.agent))
	} else {
		sb.WriteString(p.agent)
	}
	sb.WriteString(labelSuffixOpen)
	sb.WriteString(p.suffix)
	sb.WriteString(labelSuffixEnd)
	if p.id != "" {
		sb.WriteString(labelTailSep)
		sb.WriteString(p.id)
	}
	return sb.String()
}

// splitPaneLabel parses a pane label. ok is false when the label was not
// written by this provider: no tail is read unless it follows a parenthesised
// non-empty suffix, neither suffix nor agent may be empty, and a tag must end
// at the first labelTagClose with nothing after it. A label that does not
// parse names no session; the caller never guesses.
func splitPaneLabel(label string) (paneParts, bool) {
	if label == "" {
		return paneParts{}, false
	}
	rest, id := label, ""
	if !strings.HasSuffix(rest, labelSuffixEnd) {
		i := strings.LastIndex(rest, labelTailSep)
		if i < 0 {
			return paneParts{}, false
		}
		id = rest[i+len(labelTailSep):]
		if id == "" || strings.Contains(id, " ") {
			return paneParts{}, false
		}
		rest = rest[:i]
		if !strings.HasSuffix(rest, labelSuffixEnd) {
			return paneParts{}, false
		}
	}
	i := strings.LastIndex(rest, labelSuffixOpen)
	if i < 0 {
		return paneParts{}, false
	}
	prefix := rest[:i]
	suffix := rest[i+len(labelSuffixOpen) : len(rest)-len(labelSuffixEnd)]
	if prefix == "" || suffix == "" {
		return paneParts{}, false
	}
	var p paneParts
	p.suffix, p.id = suffix, id
	if strings.HasPrefix(prefix, labelTagOpen) {
		// The tag's separator is the " (" the label uses, so the leftover
		// prefix is "[agent]" and the tag ends at the agent's final "]".
		if !strings.HasSuffix(prefix, "]") || len(prefix) < len(labelTagOpen)+1+1 {
			return paneParts{}, false
		}
		p.agent, p.tagged = prefix[len(labelTagOpen):len(prefix)-1], true
		// A first-close separator inside the agent means the tag was not
		// written by this provider: the reader would end it earlier.
		if p.agent == "" || strings.Contains(p.agent, labelTagClose) {
			return paneParts{}, false
		}
	} else {
		p.agent = prefix
	}
	return p, true
}

// paneSuffix returns name as a pane label suffix: the name verbatim, escaped
// when it begins with the pool marker or with the escape so the reader cannot
// mistake it for a pool identity.
func paneSuffix(name string) string {
	if name == "" {
		return ""
	}
	if name[0] == paneLabelShortForm[0] || name[0] == paneSuffixEscape[0] {
		return paneSuffixEscape + name
	}
	return name
}

// unescapePaneSuffix returns the session name a suffix holds and whether the
// writer escaped it. An escaped suffix is always a complete name, never a pool
// identity.
func unescapePaneSuffix(suffix string) (string, bool) {
	if rest, ok := strings.CutPrefix(suffix, paneSuffixEscape); ok {
		return rest, true
	}
	return suffix, false
}

// namesSession reports whether the label names session name. The suffix is the
// identity, never the "#<id>" tail: a marked suffix (the short pool form) means
// name is Sanitize(agent)+"-"+marker-tail; an unmarked suffix is a complete
// session name (the long and town forms). A shortened agent keeps the identity,
// because the parenthesis survives the cut.
//
// Only the unescaped marked form is read as a pool identity. Reading an
// unmarked tagged suffix as Sanitize(agent)+"-"+suffix would let one label name
// two sessions: the pool seat and a session literally named the suffix (the
// town form "[worker] (seat)" for session "seat" is byte-for-byte the unmarked
// pool form for "worker-seat"). The marker, and the escape that takes a name
// out from under it, is what keeps each label to one session.
func (p paneParts) namesSession(name SessionName) bool {
	suffix, escaped := unescapePaneSuffix(p.suffix)
	if !escaped && strings.HasPrefix(suffix, paneLabelShortForm) {
		// Short pool form: the parentheses hold the marked bead id.
		bead := suffix[len(paneLabelShortForm):]
		if bead == "" || p.agent == "" || strings.HasSuffix(p.agent, paneLabelShortened) {
			return false
		}
		return sanitizeQualified(p.agent)+"-"+bead == string(name)
	}
	return suffix == string(name)
}
