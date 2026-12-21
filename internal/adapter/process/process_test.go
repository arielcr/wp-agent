package process_test

import (
	"context"
	"runtime"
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

func TestRunCapturesOutputAndExitCode(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`printf out; printf err >&2; exit 3`)

	out, err := process.Run(t.Context(), name, args, 5*time.Second, 1024)

	require.NoError(t, err)
	assert.Equal(t, "out", out.Stdout)
	assert.Equal(t, "err", out.Stderr)
	assert.Equal(t, 3, out.ExitCode)
}

func TestRunPassesArgumentsUntouched(t *testing.T) {
	skipOnWindows(t)
	arg := `a b "c" 'd' $(echo x) ; | *`

	out, err := process.Run(t.Context(), "sh", []string{"-c", `printf %s "$1"`, "sh", arg}, 5*time.Second, 1024)

	require.NoError(t, err)
	assert.Equal(t, arg, out.Stdout)
}

func TestRunOwnDeadlineIsTimeout(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`sleep 5`)

	start := time.Now()
	_, err := process.Run(t.Context(), name, args, 100*time.Millisecond, 1024)

	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunCallerDeadlineIsTimeoutWrappingDeadlineExceeded(t *testing.T) {
	skipOnWindows(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	name, args := sh(`sleep 5`)

	_, err := process.Run(ctx, name, args, time.Minute, 1024)

	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRunCallerCancelWrapsCanceled(t *testing.T) {
	skipOnWindows(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	name, args := sh(`sleep 5`)

	_, err := process.Run(ctx, name, args, time.Minute, 1024)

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
			_, err := process.Run(t.Context(), name, args, 10*time.Second, 1000)

			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
			assert.Contains(t, err.Error(), "larger than the limit of 1000 bytes")
			assert.Less(t, time.Since(start), 5*time.Second)
		})
	}
}

func TestRunOutputAtLimitIsFine(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`printf 12345`)

	out, err := process.Run(t.Context(), name, args, 5*time.Second, 5)

	require.NoError(t, err)
	assert.Equal(t, "12345", out.Stdout)
}

func TestRunDoesNotHangWhenGrandchildKeepsPipeOpen(t *testing.T) {
	skipOnWindows(t)
	name, args := sh(`sleep 4 & echo done`)

	start := time.Now()
	out, err := process.Run(t.Context(), name, args, 30*time.Second, 1024)

	require.NoError(t, err)
	assert.Equal(t, "done\n", out.Stdout)
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunMissingProgram(t *testing.T) {
	_, err := process.Run(t.Context(), "wp-agent-no-such-program", nil, time.Second, 1024)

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
