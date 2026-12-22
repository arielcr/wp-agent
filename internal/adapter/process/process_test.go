package process_test

import (
	"context"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/process"
	"github.com/arielcr/wp-agent/internal/domain"
)

func skipOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the tests run sh")
	}
}

func sh(script string) (string, []string) { return "sh", []string{"-c", script} }

// environ is the environment of the programs the tests run.
var environ = os.Environ()

func TestRunCapturesOutputAndExitCode(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`printf out; printf err >&2; exit 3`)

	out, err := process.Run(t.Context(), name, args, environ, 5*time.Second, 1024)

	require.NoError(t, err)
	assert.Equal(t, "out", out.Stdout)
	assert.Equal(t, "err", out.Stderr)
	assert.Equal(t, 3, out.ExitCode)
}

func TestRunPassesArgumentsUntouched(t *testing.T) {
	skipOnWindows(t)
	arg := `a b "c" 'd' $(echo x) ; | *`

	out, err := process.Run(t.Context(), "sh", []string{"-c", `printf %s "$1"`, "sh", arg}, environ, 5*time.Second, 1024)

	require.NoError(t, err)
	assert.Equal(t, arg, out.Stdout)
}

func TestRunOwnDeadlineIsTimeout(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`sleep 5`)

	start := time.Now()
	_, err := process.Run(t.Context(), name, args, environ, 100*time.Millisecond, 1024)

	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunCallerDeadlineIsTimeoutWrappingDeadlineExceeded(t *testing.T) {
	skipOnWindows(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	name, args := sh(`sleep 5`)

	_, err := process.Run(ctx, name, args, environ, time.Minute, 1024)

	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRunCallerCancelWrapsCanceled(t *testing.T) {
	skipOnWindows(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	name, args := sh(`sleep 5`)

	_, err := process.Run(ctx, name, args, environ, time.Minute, 1024)

	require.ErrorIs(t, err, context.Canceled)
	var te *domain.ToolError
	assert.NotErrorAs(t, err, &te)
}

func TestRunOutputOverLimitStopsProgram(t *testing.T) {
	skipOnWindows(t)
	for _, stream := range []string{"1", "2"} {
		t.Run("fd"+stream, func(t *testing.T) {
			name, args := sh(`yes x >&` + stream)

			start := time.Now()
			_, err := process.Run(t.Context(), name, args, environ, 10*time.Second, 1000)

			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
			assert.Contains(t, err.Error(), "larger than the limit of 1000 bytes")
			assert.ErrorIs(t, err, domain.ErrOutputLimit)
			assert.Less(t, time.Since(start), 5*time.Second)
		})
	}
}

func TestRunOutputAtLimitIsFine(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`printf 12345`)

	out, err := process.Run(t.Context(), name, args, environ, 5*time.Second, 5)

	require.NoError(t, err)
	assert.Equal(t, "12345", out.Stdout)
}

func TestRunDoesNotHangWhenGrandchildKeepsPipeOpen(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`sleep 4 & echo done`)

	start := time.Now()
	out, err := process.Run(t.Context(), name, args, environ, 30*time.Second, 1024)

	require.NoError(t, err)
	assert.Equal(t, "done\n", out.Stdout)
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunMissingProgram(t *testing.T) {
	_, err := process.Run(t.Context(), "wp-agent-no-such-program", nil, environ, time.Second, 1024)

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "wp-agent-no-such-program")
	assert.Contains(t, err.Error(), "PATH")
}

func TestWithTimeout(t *testing.T) {
	tests := []struct {
		name string
		d    time.Duration
		want []string
	}{
		{"whole seconds", 30 * time.Second, []string{"timeout", "30", "wp", "x"}},
		{"rounds up", 1500 * time.Millisecond, []string{"timeout", "2", "wp", "x"}},
		{"minimum of one", 10 * time.Millisecond, []string{"timeout", "1", "wp", "x"}},
		{"zero", 0, []string{"timeout", "1", "wp", "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			argv := []string{"wp", "x"}
			assert.Equal(t, tt.want, process.WithTimeout(argv, tt.d))
			assert.Equal(t, []string{"wp", "x"}, argv, "the input must not change")
		})
	}
}

func TestRunPassesOnlyTheGivenEnvironment(t *testing.T) {
	skipOnWindows(t)
	t.Setenv("ACME_PASSWORD", "example-password")

	for _, tt := range []struct {
		name string
		env  []string
		want string
	}{
		{"the given variables", []string{"ACME_A=1"}, "ACME_A=1\n"},
		{"nil is none, not this process's", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, err := process.Run(t.Context(), "/usr/bin/env", nil, tt.env, 5*time.Second, 1<<16)

			require.NoError(t, err)
			assert.Equal(t, tt.want, out.Stdout)
		})
	}
}

func TestEnvironLeavesOutSecrets(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-example-key")
	t.Setenv("ANTHROPIC_BASE_URL", "https://example.com")
	t.Setenv("WP_AGENT_MODEL", "claude-sonnet-5-5")
	t.Setenv("ACME_LOGIN", "editor")
	t.Setenv("ACME_PASSWORD", "example-password")
	t.Setenv("ACME_UNRELATED", "kept")
	t.Setenv("MY_ANTHROPIC_NOTE", "kept too")

	var names []string
	for _, kv := range process.Environ([]string{"ACME_LOGIN", "ACME_PASSWORD"}) {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}

	for _, gone := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "WP_AGENT_MODEL", "ACME_LOGIN", "ACME_PASSWORD"} {
		assert.False(t, slices.Contains(names, gone), "%s is passed on", gone)
	}
	for _, kept := range []string{"ACME_UNRELATED", "MY_ANTHROPIC_NOTE", "PATH"} {
		assert.True(t, slices.Contains(names, kept), "%s is left out", kept)
	}
}
