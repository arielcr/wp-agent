package testenv_test

import (
	"fmt"
	"os"
	"path/filepath"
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

// The docker CLI reads its config, and the context it uses (Colima's or
// OrbStack's, say), from $HOME/.docker unless DOCKER_CONFIG says otherwise, so
// the isolation keeps it pointing at the original one.
func TestIsolateAnthropicKeepsTheDockerConfig(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"home", "someone")
	tests := []struct {
		name  string
		value *string // nil: unset
		want  string
	}{
		{"unset", nil, filepath.Join(home, ".docker")},
		{"empty", ptr(""), filepath.Join(home, ".docker")},
		{"set", ptr("/srv/docker-config"), "/srv/docker-config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setHome(t, home)
			setOrUnset(t, "DOCKER_CONFIG", tt.value)

			dir := testenv.IsolateAnthropic(t)

			assert.Equal(t, tt.want, os.Getenv("DOCKER_CONFIG"))
			assert.Equal(t, dir, os.Getenv("HOME"), "HOME is still isolated")
		})
	}
}

func TestIsolateAnthropicMainKeepsTheDockerConfig(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"home", "someone")
	tests := []struct {
		name  string
		value *string // nil: unset
		want  string
	}{
		{"unset", nil, filepath.Join(home, ".docker")},
		{"empty", ptr(""), filepath.Join(home, ".docker")},
		{"set", ptr("/srv/docker-config"), "/srv/docker-config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, name := range []string{"ANTHROPIC_CONFIG_DIR", "XDG_CONFIG_HOME", "APPDATA"} {
				t.Setenv(name, "") // restored after the test, as it changes them
			}
			setHome(t, home)
			setOrUnset(t, "DOCKER_CONFIG", tt.value)
			m := &fakeM{t: t}

			testenv.IsolateAnthropicMain(m)

			assert.Equal(t, tt.want, m.docker)
			assert.Equal(t, m.dir, m.env["HOME"], "HOME is still isolated")
		})
	}
}

func ptr(s string) *string { return &s }

// setHome sets the home directory for the rest of the test, as
// os.UserHomeDir reads it on every system.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// setOrUnset sets a variable for the rest of the test, or unsets it when
// value is nil.
func setOrUnset(t *testing.T, name string, value *string) {
	t.Helper()
	t.Setenv(name, "") // restores the original value after the test
	if value == nil {
		require.NoError(t, os.Unsetenv(name))
		return
	}
	t.Setenv(name, *value)
}

// fakeM stands for a *testing.M: Run records what the tests would see.
type fakeM struct {
	t      *testing.T
	dir    string
	env    map[string]string
	unset  []string
	docker string
	result int
}

func (m *fakeM) Run() int {
	m.dir = os.Getenv("ANTHROPIC_CONFIG_DIR")
	m.docker = os.Getenv("DOCKER_CONFIG")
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
		"DOCKER_CONFIG": "/home/someone/.docker",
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
