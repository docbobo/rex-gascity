package main

import (
	"strings"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/provider"
)

// TestListenerDoctorRowPIDRecord pins the doctor row's pid evidence: the row
// prints the absolute pid record path so an operator can locate the record, and
// reports verification (is the pid a live listener of this build) as its own
// field, separate from the build match. The path stays visible even when the
// record is missing or the city could not be read.
func TestListenerDoctorRowPIDRecord(t *testing.T) {
	const pidPath = "/state/city/listener/listener.pid"
	cases := []struct {
		name     string
		row      provider.ListenerCityDoctor
		contains []string
	}{
		{
			name: "verified live listener of this build",
			row: provider.ListenerCityDoctor{
				City: "city", Dir: "/state/city", State: provider.ListenerStateRunning,
				Pid: 1234, PidPath: pidPath, Identity: true, ProcessAlive: true,
				PidBuildID: "v1+abc", CurrentBuildID: "v1+abc", ObservedBuildID: "v1+abc",
			},
			contains: []string{
				"pid=1234",
				"pid_path=" + pidPath,
				"verified=true",
				"observed=v1+abc",
			},
		},
		{
			name: "missing pid record still names the path",
			row: provider.ListenerCityDoctor{
				City: "city", Dir: "/state/city", State: provider.ListenerStateStopped,
				Pid: 0, PidPath: pidPath, Identity: false,
				CurrentBuildID: "v1+abc",
			},
			contains: []string{
				"pid_path=" + pidPath,
				"verified=false",
			},
		},
		{
			name: "verification is separate from the build match",
			row: provider.ListenerCityDoctor{
				City: "city", Dir: "/state/city", State: provider.ListenerStateWrongBuild,
				Pid: 1234, PidPath: pidPath, Identity: true, ProcessAlive: true,
				PidBuildID: "v2+def", CurrentBuildID: "v1+abc", ObservedBuildID: "v2+def",
			},
			contains: []string{
				"verified=true",
				"build_id=v1+abc",
				"observed=v2+def",
			},
		},
		{
			name: "unreadable city still names the pid path",
			row: provider.ListenerCityDoctor{
				City: "city", Dir: "/state/city", PidPath: pidPath,
				Err: "permission denied",
			},
			contains: []string{
				"state=unreadable",
				"pid_path=" + pidPath,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := tc.row
			row.ThresholdMaxAge = time.Minute
			row.ThresholdStaleAfter = time.Minute
			out := listenerDoctorRow(row)
			if !strings.Contains(out, "state=") {
				t.Fatalf("row %q has no state=", out)
			}
			for _, want := range tc.contains {
				if !strings.Contains(out, want) {
					t.Errorf("row %q does not contain %q", out, want)
				}
			}
		})
	}
}
