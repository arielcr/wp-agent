package testenv_test

import (
	"fmt"
	"os"
	"strings"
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

// fakeM stands for a *testing.M: Run records what the tests would see.
type fakeM struct {
	t      *testing.T
	dir    string
	env    map[string]string
	unset  []string
	result int
}

func (m *fakeM) Run() int {
	m.dir = os.Getenv("ANTHROPIC_CONFIG_DIR")
	m.env = map[string]string{}
	for _, name := range []string{"ANTHROPIC_CONFIG_DIR", "XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA"} {
		m.env[name] = os.Getenv(name)
	}
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ANTHROPIC_") && !strings.HasPrefix(kv, "ANTHROPIC_CONFIG_DIR=") {
			m.unset = append(m.unset, kv)
		}
	}
	entries, err := os.ReadDir(m.dir)
	require.NoError(m.t, err)
	assert.Empty(m.t, entries, "the directory is empty")
	return m.result
}

func TestIsolateAnthropicMain(t *testing.T) {
	// t.Setenv restores every one of them after the test.
	for name, value := range map[string]string{
		"ANTHROPIC_API_KEY": "sk-ant-example", "ANTHROPIC_PROFILE": "work", "ANTHROPIC_BASE_URL": "https://proxy.example.com",
		"ANTHROPIC_SOMETHING_NEW": "x", "ANTHROPIC_CONFIG_DIR": "/home/someone/.config/anthropic",
		"HOME": "/home/someone", "XDG_CONFIG_HOME": "/home/someone/.config", "USERPROFILE": `C:\Users\someone`, "APPDATA": `C:\Users\someone\AppData`,
	} {
		t.Setenv(name, value)
	}
	m := &fakeM{t: t, result: 7}

	code := testenv.IsolateAnthropicMain(m)

	assert.Equal(t, 7, code, "the exit code of the tests")
	assert.Empty(t, m.unset, "every ANTHROPIC_* variable is unset")
	require.NotEmpty(t, m.dir)
	for name, value := range m.env {
		assert.Equal(t, m.dir, value, name)
	}
	_, err := os.Stat(m.dir)
	assert.ErrorIs(t, err, os.ErrNotExist, "the directory is removed afterwards")
}
