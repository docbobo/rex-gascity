package cityscope

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testLabels() Labels {
	return Labels{
		Canonical: func(city string) string { return "[city] " + city },
		Legacy:    func(city string) string { return "gc:" + city },
	}
}

// fakeRecords is the ownership evidence a test supplies instead of a real
// binding store: the names one directory's records carry.
type fakeRecords map[string]fakeDir

type fakeDir struct {
	names   []string
	unnamed int
	err     error
}

func (f fakeRecords) Names(dir string) (map[string]bool, int, error) {
	d := f[dir]
	if d.err != nil {
		return nil, 0, d.err
	}
	names := map[string]bool{}
	for _, n := range d.names {
		names[n] = true
	}
	return names, d.unnamed, nil
}

func (f fakeRecords) Effective(dir, decoded string) string {
	d := f[dir]
	if len(d.names) == 1 && decoded == "default" {
		return d.names[0]
	}
	return decoded
}

func TestSafeNameEncoding(t *testing.T) {
	if got := safeName("acme"); got != "acme" {
		t.Errorf("safeName(acme) = %q", got)
	}
	if got := safeName("Acme"); got != "%41cme" {
		t.Errorf("safeName(Acme) = %q, want %%41cme", got)
	}
	if got := safeName(""); got != "%00" {
		t.Errorf("empty = %q", got)
	}
}

func TestSafeNameByteDistinct(t *testing.T) {
	if safeName("a/b") == safeName("a_b") {
		t.Error("a/b and a_b encode alike")
	}
}

func TestSafeNameInjective(t *testing.T) {
	if safeName("a/b") == safeName("a_b-c14cddc0") {
		t.Error(`"a/b" and "a_b-c14cddc0" collide`)
	}
	for _, c := range []string{"..", "."} {
		got := safeName(c)
		if got == "." || got == ".." || strings.ContainsAny(got, `/\\.`) {
			t.Errorf("safeName(%q) = %q", c, got)
		}
		for _, o := range []string{"", "_", "city", "%2E", "%2E%2E", "a"} {
			if o != c && safeName(o) == got {
				t.Errorf("safeName(%q) == safeName(%q)", c, o)
			}
		}
	}
	for _, c := range []string{"a", "z", "0", "9", "-"} {
		if safeName(c) != c {
			t.Errorf("safeName(%q) = %q, want kept", c, safeName(c))
		}
	}
}

func TestSafeNameRoundTrip(t *testing.T) {
	for _, city := range []string{"acme", "Acme", "a/b", "Shady_Sands", "café", "a b", "..", "a%2Fb", "%00"} {
		enc := safeName(city)
		got, ok := decodeSafeName(enc)
		if !ok || got != city {
			t.Errorf("decodeSafeName(safeName(%q)) = %q, %v", city, got, ok)
		}
	}
}

func TestDecodeSafeNameRejects(t *testing.T) {
	for _, bad := range []string{"", "a/b", "A", "%4", "%4g", "%41CME", "_"} {
		if got, ok := decodeSafeName(bad); ok {
			t.Errorf("decodeSafeName(%q) = %q, want rejection", bad, got)
		}
	}
}

func TestBasePrecedence(t *testing.T) {
	cases := []struct {
		name string
		env  Env
		want string
		err  bool
	}{
		{name: "exec", env: Env{ExecStateDir: "/tmp/exec", RexStateDir: "/tmp/rex", XDGStateHome: "/tmp/xdg"}, want: "/tmp/exec"},
		{name: "rex", env: Env{RexStateDir: "/tmp/rex", XDGStateHome: "/tmp/xdg"}, want: "/tmp/rex"},
		{name: "xdg", env: Env{XDGStateHome: "/tmp/xdg"}, want: filepath.Join("/tmp/xdg", "rex-gascity")},
		{name: "home", env: Env{Home: "/home/u"}, want: filepath.Join("/home/u", ".local", "state", "rex-gascity")},
		{name: "relative exec", env: Env{ExecStateDir: "relative"}, err: true},
		{name: "no home", env: Env{}, err: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.env.Base()
			if tc.err {
				if err == nil {
					t.Fatalf("Base() = %q, want error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("Base() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestCandidates(t *testing.T) {
	cases := []struct {
		name string
		env  Env
		want []string
	}{
		{
			name: "pinned by name",
			env:  Env{ExecCityName: "mycity", ExecCityPath: "/rigs/other", RexCity: "third"},
			want: []string{"mycity"},
		},
		{
			name: "pinned by path",
			env:  Env{ExecCityPath: "/rigs/some/city", RexCity: "third"},
			want: []string{"city"},
		},
		{
			name: "pinned by rex city",
			env:  Env{RexCity: "rexcity"},
			want: []string{"rexcity"},
		},
		{
			name: "unpinned",
			env:  Env{CityPath: "/rigs/incidental", City: "incidental"},
			want: []string{"default", "incidental"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Candidates(tc.env); !slices.Equal(got, tc.want) {
				t.Fatalf("Candidates() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLabelsSet(t *testing.T) {
	got := testLabels().Set([]string{"a", "b", "a"})
	want := []string{"[city] a", "[city] b", "gc:a", "gc:b"}
	if !slices.Equal(got, want) {
		t.Fatalf("Set = %v, want %v", got, want)
	}
}

func TestResolvePinned(t *testing.T) {
	base := t.TempDir()
	s, err := Resolve(Env{ExecStateDir: base, ExecCityName: "Acme"}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if s.City() != "Acme" {
		t.Errorf("City = %q", s.City())
	}
	wantDirs := []string{filepath.Join(base, "%41cme")}
	if !slices.Equal(s.Dirs(), wantDirs) || s.CanonicalDir() != wantDirs[0] {
		t.Errorf("Dirs = %v, CanonicalDir = %q", s.Dirs(), s.CanonicalDir())
	}
	if want := []string{"[city] Acme", "gc:Acme"}; !slices.Equal(s.Labels(), want) {
		t.Errorf("Labels = %v, want %v", s.Labels(), want)
	}
}

func TestResolveUnpinnedDiscoversSiblings(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "%41cme"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A directory safeName would never produce is not a namespace.
	if err := os.MkdirAll(filepath.Join(base, "Stray"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Resolve(Env{ExecStateDir: base}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if s.City() != "default" {
		t.Errorf("City = %q, want default", s.City())
	}
	wantDirs := []string{filepath.Join(base, "default"), filepath.Join(base, "%41cme")}
	if !slices.Equal(s.Dirs(), wantDirs) {
		t.Errorf("Dirs = %v, want %v", s.Dirs(), wantDirs)
	}
	wantLabels := []string{"[city] default", "[city] Acme", "gc:default", "gc:Acme"}
	if !slices.Equal(s.Labels(), wantLabels) {
		t.Errorf("Labels = %v, want %v", s.Labels(), wantLabels)
	}
}

func TestResolveRelativeExecDirFails(t *testing.T) {
	if _, err := Resolve(Env{ExecStateDir: "relative"}, testLabels()); err == nil {
		t.Fatal("FromEnv with a relative GC_EXEC_STATE_DIR = nil error")
	}
}

func TestOwner(t *testing.T) {
	if got := Owner("/b/acme", "acme", fakeRecords{}); got != "" {
		t.Errorf("Owner(self) = %q", got)
	}
	rec := fakeRecords{
		"/b/old":     {names: []string{"acme"}},
		"/b/mixed":   {names: []string{"acme", "other"}},
		"/b/unnamed": {names: []string{"acme"}, unnamed: 1},
		"/b/default": {names: []string{"acme"}},
	}
	if got := Owner("/b/old", "old", rec); got != "acme" {
		t.Errorf("Owner(fallback) = %q, want acme", got)
	}
	if got := Owner("/b/mixed", "mixed", rec); got != "" {
		t.Errorf("Owner(mixed) = %q, want none", got)
	}
	if got := Owner("/b/unnamed", "unnamed", rec); got != "" {
		t.Errorf("Owner(unnamed) = %q, want none", got)
	}
	if got := Owner("/b/default", "default", rec); got != "acme" {
		t.Errorf("Owner(default) = %q, want acme", got)
	}
}

func TestForeignNames(t *testing.T) {
	rec := fakeRecords{"/b/x": {names: []string{"z", "a", "x"}}}
	if got, want := ForeignNames("/b/x", "x", rec), []string{"a", "z"}; !slices.Equal(got, want) {
		t.Errorf("ForeignNames = %v, want %v", got, want)
	}
	if got := ForeignNames("/b/x", "x", fakeRecords{"/b/x": {err: errors.New("boom")}}); got != nil {
		t.Errorf("ForeignNames(error) = %v, want nil", got)
	}
}

func TestHasFallbackSource(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"acme", "src"} {
		if err := os.MkdirAll(filepath.Join(base, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rec := fakeRecords{filepath.Join(base, "src"): {names: []string{"acme"}}}
	if !HasFallbackSource(filepath.Join(base, "acme"), "acme", rec) {
		t.Error("HasFallbackSource = false, want true")
	}
	if HasFallbackSource(filepath.Join(base, "acme"), "other", rec) {
		t.Error("HasFallbackSource(other) = true, want false")
	}
}

func TestCycle(t *testing.T) {
	rec := fakeRecords{
		"/b/a": {names: []string{"b"}},
		"/b/b": {names: []string{"a"}},
	}
	if got := Cycle("/b/a", "a", rec); len(got) == 0 {
		t.Fatal("Cycle = nil, want a chain")
	}
	if got := Cycle("/b/a", "a", fakeRecords{}); got != nil {
		t.Errorf("Cycle(self) = %v, want nil", got)
	}
}

func TestHasState(t *testing.T) {
	dir := t.TempDir()
	ok, err := HasState(dir)
	if err != nil || ok {
		t.Fatalf("HasState(empty) = %v, %v", ok, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "format-version"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, err := HasState(dir); err != nil || !ok {
		t.Fatalf("HasState(marker) = %v, %v", ok, err)
	}
	// A marker says the city exists, but it says nothing about whether its
	// binding records can be read. Only a missing bindings dir is absence for
	// a marker-only city; a path that cannot be listed is a read error.
	if err := os.WriteFile(filepath.Join(dir, "bindings"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, err := HasState(dir); err == nil || ok {
		t.Fatalf("HasState(marker, bindings file) = %v, %v; want an error", ok, err)
	}
}

func TestFromDiskWalk(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"acme", "zeta"} {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Join(dir, "bindings"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "format-version"), []byte("2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The legacy "default" dir holds acme's records: it is a source, and its
	// canonical destination is base/acme.
	defaultDir := filepath.Join(base, "default")
	if err := os.MkdirAll(filepath.Join(defaultDir, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := fakeRecords{defaultDir: {names: []string{"acme"}}}

	s, err := FromDisk(base, rec, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	wantDirs := []string{filepath.Join(base, "acme"), filepath.Join(base, "zeta")}
	if !slices.Equal(s.Dirs(), wantDirs) {
		t.Errorf("Dirs = %v, want %v", s.Dirs(), wantDirs)
	}
	if want := []string{defaultDir}; !slices.Equal(s.FallbackSources(), want) {
		t.Errorf("FallbackSources = %v, want %v", s.FallbackSources(), want)
	}
}

// TestFromDiskNamesTheCityItFound pins the rule that a disk walk answers in
// city names, not in encoded directory names: the same scope a pinned caller
// resolves for "Acme" must come back from the tree that caller writes.
// TestResolveAndFromDiskAgree is the plan's agreement assertion: the scope a
// pinned caller resolves and the scope a disk walk of the same base returns
// name one city, one canonical dir, one label set and the same fallback source.
func TestResolveAndFromDiskAgree(t *testing.T) {
	base := t.TempDir()
	resolved, err := Resolve(Env{ExecStateDir: base, ExecCityName: "Acme"}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	canonical := resolved.CanonicalDir()
	if err := os.MkdirAll(filepath.Join(canonical, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonical, "format-version"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A legacy dir whose records name Acme is a source the merge drains into
	// the canonical dir Resolve chose; both answers must name that dir.
	source := filepath.Join(base, "old")
	if err := os.MkdirAll(filepath.Join(source, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}

	disk, err := FromDisk(base, fakeRecords{source: {names: []string{"Acme"}}}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if disk.City() != resolved.City() {
		t.Errorf("FromDisk City = %q, Resolve City = %q", disk.City(), resolved.City())
	}
	if disk.CanonicalDir() != canonical {
		t.Errorf("FromDisk CanonicalDir = %q, Resolve CanonicalDir = %q", disk.CanonicalDir(), canonical)
	}
	if want := []string{canonical}; !slices.Equal(disk.Dirs(), want) {
		t.Errorf("FromDisk Dirs = %v, want %v", disk.Dirs(), want)
	}
	if want := []string{source}; !slices.Equal(disk.FallbackSources(), want) {
		t.Errorf("FromDisk FallbackSources = %v, want %v", disk.FallbackSources(), want)
	}
	if !slices.Equal(disk.Labels(), resolved.Labels()) {
		t.Errorf("FromDisk Labels = %v, Resolve Labels = %v", disk.Labels(), resolved.Labels())
	}
}

func TestFromDiskNamesTheCityItFound(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "%41cme")
	if err := os.MkdirAll(filepath.Join(dir, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "format-version"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := FromDisk(base, fakeRecords{}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if s.City() != "Acme" {
		t.Errorf("City = %q, want Acme", s.City())
	}
	if want := []string{"[city] Acme", "gc:Acme"}; !slices.Equal(s.Labels(), want) {
		t.Errorf("Labels = %v, want %v", s.Labels(), want)
	}
	if len(s.FallbackSources()) != 0 {
		t.Errorf("FallbackSources = %v, want none", s.FallbackSources())
	}
}

func TestFromDiskSkipsStraightAndUnmarked(t *testing.T) {
	base := t.TempDir()
	// A stray dir safeName would never produce, and an empty one: neither is a
	// city, and writing a marker into either would invent state.
	for _, name := range []string{"Stray", "empty"} {
		if err := os.MkdirAll(filepath.Join(base, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s, err := FromDisk(base, fakeRecords{}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Dirs()) != 0 {
		t.Errorf("Dirs = %v, want none", s.Dirs())
	}
}

func TestFromDiskReportsUnreadable(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "broken")
	// A bindings path that is a file cannot be listed; the city must be
	// reported instead of silently vanishing from the walk.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindings"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := FromDisk(base, fakeRecords{}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Dirs()) != 0 {
		t.Errorf("Dirs = %v, want none", s.Dirs())
	}
	un := s.Unreadable()
	if len(un) != 1 || un[0].City != "broken" || un[0].Dir != dir || un[0].Err == "" {
		t.Fatalf("Unreadable = %+v", un)
	}
}

// TestFromDiskReportsUnreadableDespiteMarker proves a version marker does not
// short-circuit the binding inspection: a city at the newest version with a
// bindings path that cannot be listed is reported instead of passing as
// already migrated with nothing to do.
func TestFromDiskReportsUnreadableDespiteMarker(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "broken")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "format-version"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindings"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := FromDisk(base, fakeRecords{}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Dirs()) != 0 {
		t.Errorf("Dirs = %v, want none", s.Dirs())
	}
	un := s.Unreadable()
	if len(un) != 1 || un[0].City != "broken" || un[0].Dir != dir || un[0].Err == "" {
		t.Fatalf("Unreadable = %+v, want one entry for the marker-only city with unlistable bindings", un)
	}
}

func TestFromDiskDefaultLast(t *testing.T) {
	base := t.TempDir()
	// "aaa" sorts before "default"; the walk still lists default last.
	if err := os.MkdirAll(filepath.Join(base, "aaa", "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "aaa", "format-version"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "default"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := FromDisk(base, fakeRecords{}, testLabels())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(base, "aaa"), filepath.Join(base, "default")}
	if !slices.Equal(s.Dirs(), want) {
		t.Errorf("Dirs = %v, want %v", s.Dirs(), want)
	}
}
