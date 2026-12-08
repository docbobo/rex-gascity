package listenerstate

import (
	"testing"
	"time"
)

// TestFreshnessBoundary covers REQ-009/R3: exactly at the bound is fresh, one
// nanosecond past it either way is stale, and maxAge == 0 disables the cache.
func TestFreshnessBoundary(t *testing.T) {
	published := time.Date(2026, 12, 8, 10, 22, 31, 412000000, time.UTC)
	const bound = time.Second
	st := State{PublishedAt: published}

	if !st.Fresh(published.Add(bound), bound) {
		t.Errorf("an age exactly at the bound must be fresh")
	}
	if st.Fresh(published.Add(bound+time.Nanosecond), bound) {
		t.Errorf("an age one nanosecond past the bound must be stale")
	}
	if !st.Fresh(published.Add(-bound), bound) {
		t.Errorf("a published_at exactly one bound in the future is within skew and must be fresh")
	}
	if st.Fresh(published.Add(-bound-time.Nanosecond), bound) {
		t.Errorf("a published_at more than one bound in the future is skew and must be stale")
	}
	if st.Fresh(published, 0) {
		t.Errorf("maxAge == 0 disables the cache and must be stale")
	}
	if st.Fresh(published, -time.Second) {
		t.Errorf("a negative maxAge must be stale")
	}
}

func TestResolveMaxAge(t *testing.T) {
	cases := []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: DefaultMaxAge},
		{raw: "3s", want: 3 * time.Second},
		{raw: "2", want: 2 * time.Second},
		{raw: "500ms", want: 500 * time.Millisecond},
		{raw: "0", want: 0},
		{raw: "garbage", wantErr: true},
		{raw: "-1", wantErr: true},
		{raw: "not-a-duration", wantErr: true},
		{raw: "0.5", want: 500 * time.Millisecond},
		// Non-finite and out-of-range bare seconds must be rejected rather
		// than converted into an invalid duration (which reads as a disabled
		// or effectively-infinite cache).
		{raw: "NaN", wantErr: true},
		{raw: "+Inf", wantErr: true},
		{raw: "-Inf", wantErr: true},
		{raw: "Infinity", wantErr: true},
		{raw: "1e20", wantErr: true},
		{raw: "1e10", wantErr: true}, // 1e19 ns exceeds the duration range
		{raw: "-1e20", wantErr: true},
	}
	for _, tc := range cases {
		got, err := ResolveMaxAge(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ResolveMaxAge(%q) = %s, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ResolveMaxAge(%q): %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ResolveMaxAge(%q) = %s, want %s", tc.raw, got, tc.want)
		}
	}
}
