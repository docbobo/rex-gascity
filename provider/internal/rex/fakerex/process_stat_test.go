package fakerex_test

import (
	"strconv"
	"strings"
	"testing"
)

// parseProcState returns the single-letter state field of a /proc/<pid>/stat
// line, or 0 when the line is malformed. The field follows the parenthesized
// comm, which may itself contain spaces and parentheses, so find the last ')'.
func parseProcState(b []byte) byte {
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) || b[i+1] != ' ' {
		return 0
	}
	return b[i+2]
}

func TestParseProcState(t *testing.T) {
	cases := []struct {
		line string
		want byte
	}{
		{"1234 (sh) Z 1 1234 1234 0 -1", 'Z'},
		{"42 (tmux: server) S 1 42 42 0 -1", 'S'},
		{"42 (weird )name) R 1 42", 'R'},
		{"garbage", 0},
		{"42 (sh)X 1", 0},
	}
	for _, c := range cases {
		if got := parseProcState([]byte(c.line)); got != c.want {
			t.Errorf("parseProcState(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}

// parseProcGroup returns the state letter and process-group id from a
// /proc/<pid>/stat line, or zeros when the line is malformed. The pgrp field
// follows state and ppid.
func parseProcGroup(b []byte) (byte, int) {
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) || b[i+1] != ' ' {
		return 0, 0
	}
	rest := strings.Fields(string(b[i+2:]))
	if len(rest) < 3 {
		return 0, 0
	}
	pgid, err := strconv.Atoi(rest[2])
	if err != nil {
		return 0, 0
	}
	return rest[0][0], pgid
}

func TestParseProcGroup(t *testing.T) {
	cases := []struct {
		line string
		want byte
		pgid int
	}{
		{"1234 (sh) Z 1 1234 1234 0 -1", 'Z', 1234},
		{"42 (tmux: server) S 1 42 42 0 -1", 'S', 42},
		{"42 (weird )name) R 1 77", 'R', 77},
		{"garbage", 0, 0},
		{"42 (sh)X 1", 0, 0},
	}
	for _, c := range cases {
		gotState, gotPgid := parseProcGroup([]byte(c.line))
		if gotState != c.want || gotPgid != c.pgid {
			t.Errorf("parseProcGroup(%q) = (%q, %d), want (%q, %d)", c.line, gotState, gotPgid, c.want, c.pgid)
		}
	}
}
