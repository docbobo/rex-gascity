package listenerstate

import "path/filepath"

// Dir is one city's listener layout: the state dir the caller selected, plus
// the listener subtree and sidecars that live under it. It is the only place
// that spells "listener" as a city-state path segment.
type Dir string

// Of is the constructor. stateDir is the city state dir the caller chose; the
// value adds no fallback and reads no environment.
func Of(stateDir string) Dir { return Dir(stateDir) }

// Subtree is the listener directory itself, the one a caller creates or clears.
func (d Dir) Subtree() string { return filepath.Join(string(d), "listener") }

// Path is the published state document the reader and the doctor read.
func (d Dir) Path() string { return filepath.Join(d.Subtree(), "state.json") }

// Heartbeat is the liveness file the listener refreshes and the spawn path
// records.
func (d Dir) Heartbeat() string { return filepath.Join(d.Subtree(), "heartbeat") }

// Pid is the sidecar holding the listener process id.
func (d Dir) Pid() string { return filepath.Join(d.Subtree(), "listener.pid") }

// Log is the child's stdout and stderr destination.
func (d Dir) Log() string { return filepath.Join(d.Subtree(), "listener.log") }

// Lock is the file that serialises spawn election.
func (d Dir) Lock() string { return filepath.Join(d.Subtree(), "spawn.lock") }
