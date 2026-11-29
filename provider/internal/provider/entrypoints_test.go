package provider_test

import (
	"reflect"
	"testing"

	"github.com/docbobo/rex-gascity/internal/provider"
)

// TestProviderExposesOnlyPortEntryPoints pins the provider's exported entry
// points to the methods the RPP dispatcher port names. Production reaches the
// provider through rppProvider (cmd/gc-runtime-rex/port.go), which calls
// StartNew, PeekLines and NudgeReport; any other exported start, peek or nudge
// method is a dead entry point that lets the liveness gate regress untested.
func TestProviderExposesOnlyPortEntryPoints(t *testing.T) {
	typ := reflect.TypeOf(&provider.Provider{})
	has := make(map[string]bool, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		has[typ.Method(i).Name] = true
	}

	for _, name := range []string{"StartNew", "PeekLines", "NudgeReport"} {
		if !has[name] {
			t.Errorf("provider.Provider is missing the port entry point %s", name)
		}
	}
	for _, name := range []string{"Start", "Peek", "Nudge", "NudgeImmediate"} {
		if has[name] {
			t.Errorf("provider.Provider still exposes the retired entry point %s", name)
		}
	}
}
