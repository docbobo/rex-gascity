package listenerstate

import (
	"fmt"
	"os"
	"path/filepath"
)

// Path is the one location the contract names: the listener subtree of the
// city state dir (R10).
func Path(stateDir string) string {
	return filepath.Join(stateDir, "listener", "state.json")
}

// ReadFile reads the published document for a city. ok=false means "no
// listener": the file is absent, unreadable, or rejected. Absence carries no
// error; a rejection carries its reason so the caller can log it once per
// process (R5) while still reading live. No caller surfaces it to the user.
func ReadFile(stateDir string) (State, bool, error) {
	data, err := os.ReadFile(Path(stateDir))
	if err != nil {
		if os.IsNotExist(err) {
			return State{}, false, nil
		}
		return State{}, false, fmt.Errorf("listenerstate: read %s: %w", Path(stateDir), err)
	}
	st, err := Parse(data)
	if err != nil {
		return State{}, false, err
	}
	return st, true, nil
}
