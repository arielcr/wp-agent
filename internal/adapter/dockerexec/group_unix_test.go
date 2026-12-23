//go:build unix

package dockerexec

import (
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/tools"
)

// TestRunDetachesOnlyADetachedCommand: only a command that sets Detached, a
// plugin update, runs in a process group of its own, out of the terminal's
// Ctrl-C. Every other command stays in wp-agent's group and dies with it.
func TestRunDetachesOnlyADetachedCommand(t *testing.T) {
	ours := strconv.Itoa(syscall.Getpgrp())
	for _, detached := range []bool{false, true} {
		r, _ := stubDocker(t, `ps -o pgid= -p $$; echo $$`)

		out, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp"}, Timeout: 5 * time.Second, MaxOutput: testMaxOutput, Detached: detached})

		require.NoError(t, err)
		fields := strings.Fields(out.Stdout)
		require.Len(t, fields, 2, out.Stdout)
		if detached {
			assert.Equal(t, fields[1], fields[0], "a group of its own")
		} else {
			assert.Equal(t, ours, fields[0], "wp-agent's group")
		}
	}
}
