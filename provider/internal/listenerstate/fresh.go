package listenerstate

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultMaxAge is the freshness bound when GC_REX_LISTENER_MAX_AGE is unset.
// The listener republishes every 1-2 s (ADR-0043), so 3 s tolerates one missed
// tick before the cache reads as "no listener" (R3).
const DefaultMaxAge = 3 * time.Second

// Fresh reports whether the document is within the freshness bound of now.
// Exactly at the bound is fresh; more than the bound away in either direction
// is stale, so clock skew reads as stale (R3). maxAge <= 0 disables the cache.
func (s State) Fresh(now time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 {
		return false
	}
	age := now.Sub(s.PublishedAt)
	return age <= maxAge && age >= -maxAge
}

// ResolveMaxAge parses GC_REX_LISTENER_MAX_AGE. Empty means DefaultMaxAge; a
// Go duration ("3s", "500ms") or a bare number of seconds ("2") is accepted;
// "0" disables the cache. Garbage is an error rather than a silent default.
func ResolveMaxAge(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultMaxAge, nil
	}
	if d, err := time.ParseDuration(raw); err == nil {
		if d < 0 {
			return 0, fmt.Errorf("listenerstate: invalid max age %q: must not be negative", raw)
		}
		return d, nil
	}
	seconds, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("listenerstate: invalid max age %q: want a duration or seconds", raw)
	}
	if seconds < 0 {
		return 0, fmt.Errorf("listenerstate: invalid max age %q: must not be negative", raw)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}
