package testenv_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestIsolateAnthropic(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-example")
	t.Setenv("ANTHROPIC_PROFILE", "work")
	t.Setenv("HOME", "/home/someone")

	dir := testenv.IsolateAnthropic(t)

	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_PROFILE"} {
		_, set := os.LookupEnv(name)
		assert.False(t, set, "%s is still set", name)
	}
	for _, name := range []string{"ANTHROPIC_CONFIG_DIR", "XDG_CONFIG_HOME", "HOME"} {
		assert.Equal(t, dir, os.Getenv(name), name)
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}
