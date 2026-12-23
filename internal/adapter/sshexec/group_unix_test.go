//go:build unix

package sshexec

import (
	"os"
	"path/filepath"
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
// plugin update, runs its ssh in a process group of its own, out of the
// terminal's Ctrl-C. Every other command stays in wp-agent's group and dies
// with it. The stub writes its process ID and waits, so the test can read its
// group.
func TestRunDetachesOnlyADetachedCommand(t *testing.T) {
	for _, detached := range []bool{false, true} {
		s := stubSSH(t, `[ "$mode" = cmd ] && { echo $$ > "$dir/pid"; sleep 1; }; exit 0`)
		s.r.opened = true
		done := make(chan error, 1)
		go func() {
			_, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"true"}, Timeout: 5 * time.Second, MaxOutput: 1 << 20, Detached: detached})
			done <- err
		}()

		var pid int
		require.Eventually(t, func() bool {
			b, err := os.ReadFile(filepath.Join(s.dir, "pid")) //nolint:gosec // The path is in the test's own temp directory.
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return err == nil && pid > 0
		}, 5*time.Second, 10*time.Millisecond)
		pgid, err := syscall.Getpgid(pid)
		require.NoError(t, err)
		require.NoError(t, <-done)

		if detached {
			assert.Equal(t, pid, pgid, "a group of its own")
		} else {
			assert.Equal(t, syscall.Getpgrp(), pgid, "wp-agent's group")
		}
	}
}
