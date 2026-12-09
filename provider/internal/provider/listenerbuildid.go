package provider

// buildReport is the build identity a caller hands the provider: the version and
// VCS revision the binary was stamped with, plus whether the tree was dirty when
// it was built. cmd/gc-runtime-rex fills it from its own versionReport, which
// already resolves the ldflags override and debug.BuildInfo settings.
type buildReport struct {
	Version  string
	Revision string
	Modified bool
}

// listenerBuildID is the identity the published listener document must carry to
// be trusted: <version>+<7-char revision>, the format the contract fixture and
// the Lua writer agree on (testdata/listener-state/state.v1.json:3). A devel
// build (no version), a dirty tree or an unknown revision has no identity, so
// that build never matches and always reads live (R4).
func listenerBuildID(rep buildReport) string {
	if rep.Version == "" || rep.Modified || rep.Revision == "" {
		return ""
	}
	rev := rep.Revision
	if len(rev) > 7 {
		rev = rev[:7]
	}
	return rep.Version + "+" + rev
}

// ListenerBuildID is listenerBuildID for callers outside the package. package
// main owns the version stamp, so it resolves the three fields and hands them
// in; the format rule stays in one place here (plan decision D2).
func ListenerBuildID(version, revision string, modified bool) string {
	return listenerBuildID(buildReport{Version: version, Revision: revision, Modified: modified})
}
