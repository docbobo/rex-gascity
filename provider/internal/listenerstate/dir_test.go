package listenerstate

import (
	"path/filepath"
	"testing"
)

// TestDirLayout pins the one city listener layout: Of keeps the state dir it is
// given, and every method derives from the single "listener" subtree. A changed
// segment or sidecar name fails here by method name.
func TestDirLayout(t *testing.T) {
	for _, stateDir := range []string{"/state/city", filepath.Join("var", "state", "city")} {
		subtree := filepath.Join(stateDir, "listener")
		cases := []struct {
			name string
			got  string
			want string
		}{
			{"Of", string(Of(stateDir)), stateDir},
			{"Subtree", Of(stateDir).Subtree(), subtree},
			{"Path", Of(stateDir).Path(), filepath.Join(subtree, "state.json")},
			{"Heartbeat", Of(stateDir).Heartbeat(), filepath.Join(subtree, "heartbeat")},
			{"Pid", Of(stateDir).Pid(), filepath.Join(subtree, "listener.pid")},
			{"Log", Of(stateDir).Log(), filepath.Join(subtree, "listener.log")},
			{"Lock", Of(stateDir).Lock(), filepath.Join(subtree, "spawn.lock")},
		}
		for _, c := range cases {
			if c.got != c.want {
				t.Errorf("Of(%q).%s() = %q, want %q", stateDir, c.name, c.got, c.want)
			}
		}
	}
}
