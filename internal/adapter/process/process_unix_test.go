//go:build unix

package process_test

import (
	"context"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/process"
	"github.com/arielcr/wp-agent/internal/tools"
)

// group runs sh, with run, to print its process group and its process ID.
func group(t *testing.T, run func(context.Context, string, []string, []string, time.Duration, int64) (tools.Output, error)) (pgid, pid string) {
	t.Helper()
	name, args := sh(`ps -o pgid= -p $$; echo $$`)
	out, err := run(t.Context(), name, args, environ, 5*time.Second, 1024)
	require.NoError(t, err)
	require.Equal(t, 0, out.ExitCode, out.Stderr)
	fields := strings.Fields(out.Stdout)
	require.Len(t, fields, 2, out.Stdout)
	return fields[0], fields[1]
}

// TestRunKeepsTheProgramInWPAgentsGroup: a program stays in wp-agent's process
// group, so it dies with wp-agent, as on a second Ctrl-C or when the terminal
// closes.
func TestRunKeepsTheProgramInWPAgentsGroup(t *testing.T) {
	pgid, _ := group(t, process.Run)

	assert.Equal(t, strconv.Itoa(syscall.Getpgrp()), pgid)
}

// TestRunDetachedKeepsTheProgramOutOfTheTerminalsSignals: Ctrl-C at a terminal
// goes to every process of its foreground group. A plugin update must outlive
// Ctrl-C, so its program runs in a process group of its own, and only
// wp-agent gets the signal.
func TestRunDetachedKeepsTheProgramOutOfTheTerminalsSignals(t *testing.T) {
	pgid, pid := group(t, process.RunDetached)

	assert.Equal(t, pid, pgid, "the program leads a process group of its own")
	assert.NotEqual(t, strconv.Itoa(syscall.Getpgrp()), pgid, "not wp-agent's")
}
