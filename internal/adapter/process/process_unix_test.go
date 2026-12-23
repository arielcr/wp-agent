//go:build unix

package process_test

import (
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/process"
)

// TestRunKeepsTheProgramOutOfTheTerminalsSignals: Ctrl-C at a terminal goes to
// every process of its foreground group. wp-agent stops a program itself when
// the run ends, and a plugin update must outlive Ctrl-C, so a program runs in a
// process group of its own, and only wp-agent gets the signal.
func TestRunKeepsTheProgramOutOfTheTerminalsSignals(t *testing.T) {
	name, args := sh(`ps -o pgid= -p $$; echo $$`)

	out, err := process.Run(t.Context(), name, args, environ, 5*time.Second, 1024)

	require.NoError(t, err)
	require.Equal(t, 0, out.ExitCode, out.Stderr)
	fields := strings.Fields(out.Stdout)
	require.Len(t, fields, 2, out.Stdout)
	assert.Equal(t, fields[1], fields[0], "the program leads a process group of its own")
	assert.NotEqual(t, strconv.Itoa(syscall.Getpgrp()), fields[0], "not wp-agent's")
}
