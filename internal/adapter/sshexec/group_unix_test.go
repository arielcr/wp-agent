//go:build unix

package sshexec

import (
	"context"
	"errors"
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

// readPID waits for the stub to write a process ID to name in its directory.
func readPID(t *testing.T, s *stub, name string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(filepath.Join(s.dir, name)) //nolint:gosec // The path is in the test's own temp directory.
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	}, 5*time.Second, 10*time.Millisecond)
	return pid
}

// gone reports whether no process has the ID pid any more.
func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

// TestOpenStartsTheMasterInAGroupOfItsOwn: ssh starts a ProxyCommand, or the
// ssh of a ProxyJump, before the master goes to the background, and that
// child keeps the group of the ssh that wp-agent started. In wp-agent's group,
// the terminal's Ctrl-C, or a closed terminal, would kill it, and with it the
// master and a plugin update that runs through it. The stub starts a child,
// as ssh starts the proxy, and exits, as ssh -f does once the master is up.
func TestOpenStartsTheMasterInAGroupOfItsOwn(t *testing.T) {
	s := stubSSH(t, `case $mode in
  master) sleep 30 & echo $! > "$dir/proxy"; echo $$ > "$dir/master"; exit 0 ;;
  check|exit) exit 0 ;;
  cmd) exec sh -c "$cmd" ;;
esac`)

	require.NoError(t, s.r.Open(t.Context()))

	master, proxy := readPID(t, s, "master"), readPID(t, s, "proxy")
	t.Cleanup(func() { _ = syscall.Kill(proxy, syscall.SIGKILL) })
	pgid, err := syscall.Getpgid(proxy)
	require.NoError(t, err)
	assert.Equal(t, master, pgid, "the proxy is in the group that the master's ssh leads")
	assert.NotEqual(t, syscall.Getpgrp(), pgid, "not in wp-agent's group, which the terminal's signals reach")
}

// TestOpenCancelledStopsTheMastersProxy: Ctrl-C while the master connects
// no longer reaches its proxy, so ending the run kills the master's whole
// group, and no proxy is left behind.
func TestOpenCancelledStopsTheMastersProxy(t *testing.T) {
	s := stubSSH(t, `case $mode in
  master) sleep 30 & echo $! > "$dir/proxy"; exec sleep 30 ;;
  *) exit 0 ;;
esac`)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.r.Open(ctx) }()
	proxy := readPID(t, s, "proxy")
	t.Cleanup(func() { _ = syscall.Kill(proxy, syscall.SIGKILL) })

	cancel()

	require.Error(t, <-done)
	assert.Eventually(t, func() bool { return gone(proxy) }, 5*time.Second, 10*time.Millisecond, "the proxy is still running")
}
