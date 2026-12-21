package testenv_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// recorder is a testing.TB that records what the helper asks of it. The
// embedded interface is nil: any other method panics, which the test wants.
type recorder struct {
	testing.TB
	skipped, failed string
}

func (r *recorder) Helper() {}

func (r *recorder) Skipf(format string, args ...any) {
	r.skipped = fmt.Sprintf(format, args...)
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
}

func TestUnavailable(t *testing.T) {
	tests := []struct {
		name        string
		value       string
		wantSkipped string
		wantFailed  string
	}{
		{"unset", "", "the demo is down (boom)", ""},
		{"zero", "0", "the demo is down (boom)", ""},
		{"required", "1", "", "the demo is down (boom)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(testenv.RequireDemoVar, tc.value)
			r := &recorder{}

			testenv.Unavailable(r, "the demo is down (%v)", "boom")

			assert.Equal(t, tc.wantSkipped, r.skipped)
			assert.Equal(t, tc.wantFailed, r.failed)
		})
	}
}

func TestRequireDemoVarName(t *testing.T) {
	assert.Equal(t, "WP_AGENT_REQUIRE_DEMO", testenv.RequireDemoVar)
}
