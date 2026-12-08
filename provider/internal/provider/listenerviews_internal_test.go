package provider

import "testing"

// TestListenerBuildID pins the one identity the published document must carry to
// be trusted: <version>+<7-char revision>. A devel build, a dirty tree or an
// unknown revision yields no identity at all, so that build always reads live
// (R4).
func TestListenerBuildID(t *testing.T) {
	tests := []struct {
		name string
		rep  buildReport
		want string
	}{
		{
			name: "release",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e4ae2f3b1d4c5"},
			want: "2026.12.02+669e4ae",
		},
		{
			name: "already seven",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e4ae"},
			want: "2026.12.02+669e4ae",
		},
		{
			name: "short revision",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e"},
			want: "2026.12.02+669e",
		},
		{
			name: "devel",
			rep:  buildReport{Revision: "669e4ae2f3b1d4c5"},
			want: "",
		},
		{
			name: "dirty",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e4ae2f3b1d4c5", Modified: true},
			want: "",
		},
		{
			name: "no revision",
			rep:  buildReport{Version: "2026.12.02"},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listenerBuildID(tt.rep); got != tt.want {
				t.Errorf("listenerBuildID(%+v) = %q, want %q", tt.rep, got, tt.want)
			}
		})
	}
}
