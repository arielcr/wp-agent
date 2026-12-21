//go:build integration

package sshexec_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/sshexec"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

const demoHost = "wp-agent-demo"

// demoEnv puts a wrapper named ssh first on PATH. It runs the real ssh with
// the demo's own configuration, so the user's ~/.ssh is never read. It returns
// a directory that holds every socket directory of the test.
func demoEnv(t *testing.T) (tmp string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the wrapper is a shell script")
	}
	realSSH, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("ssh is not installed")
	}
	_, file, _, _ := runtime.Caller(0)
	config := filepath.Join(filepath.Dir(file), "..", "..", "..", "demo", ".ssh", "config")
	if _, err := os.Stat(config); err != nil {
		t.Skip("the demo SSH keys do not exist: run `make demo-up demo-ssh-up`")
	}

	bin := t.TempDir()
	script := "#!/bin/sh\nexec '" + realSSH + "' -F '" + config + "' \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755)) //nolint:gosec // A test wrapper must be executable.
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Short, because the socket path is limited and macOS temp paths are long.
	tmp, err = os.MkdirTemp("/tmp", "wpa-it-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	return tmp
}

// openDemo returns a Runner for the demo SSH server, or skips the test when the
// demo isn't running.
func openDemo(t *testing.T) (r *sshexec.Runner, tmp string) {
	t.Helper()
	tmp = demoEnv(t)
	r = sshexec.New(demoHost)
	if err := r.Open(t.Context()); err != nil {
		if domain.KindOf(err) == domain.KindConnectionLost {
			t.Skipf("the demo SSH server is not running (%v): run `make demo-up demo-ssh-up`", err)
		}
		require.NoError(t, err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, tmp
}

func run(t *testing.T, r *sshexec.Runner, argv ...string) tools.Output {
	t.Helper()
	out, err := r.Run(t.Context(), tools.Command{Argv: argv})
	require.NoError(t, err)
	return out
}

func TestIntegrationWPCLIInfo(t *testing.T) {
	r, _ := openDemo(t)

	out := run(t, r, "wp", "cli", "version")

	assert.Zero(t, out.ExitCode, out.Stderr)
	assert.Contains(t, out.Stdout, "WP-CLI")
}

func TestIntegrationHostileArgumentArrivesUnchanged(t *testing.T) {
	r, _ := openDemo(t)
	arg := "two  spaces \"double\" 'single' $(id) ; | * `id` \\ \\' end\\\nline2"

	out := run(t, r, "printf", "%s", arg)

	assert.Zero(t, out.ExitCode, out.Stderr)
	assert.Equal(t, arg, out.Stdout)
}

func TestIntegrationSeveralCommandsShareOneConnection(t *testing.T) {
	r, _ := openDemo(t)

	var conns []string
	for range 3 {
		out := run(t, r, "printenv", "SSH_CONNECTION")
		require.Zero(t, out.ExitCode, out.Stderr)
		conns = append(conns, strings.TrimSpace(out.Stdout))
	}

	require.NotEmpty(t, conns[0])
	assert.Equal(t, conns[0], conns[1], "a new connection has a new client port")
	assert.Equal(t, conns[0], conns[2])
}

func TestIntegrationKilledCommand(t *testing.T) {
	r, _ := openDemo(t)

	out := run(t, r, "sh", "-c", "kill -9 $$")

	// The login shell reports 137 itself, or ssh reports 255 when the
	// process was killed by a signal. The master is alive, so it is not a
	// lost connection.
	assert.Contains(t, []int{137, 255}, out.ExitCode)
	assert.Zero(t, run(t, r, "true").ExitCode, "the connection must still work")
}

func TestIntegrationTimedOutCommandIsNotLeftRunning(t *testing.T) {
	r, _ := openDemo(t)

	start := time.Now()
	out, err := r.Run(t.Context(), tools.Command{Argv: []string{"sleep", "4137"}, Timeout: time.Second})

	require.NoError(t, err)
	// BusyBox's timeout ends itself with SIGTERM after stopping the command,
	// and ssh reports a process killed by a signal as 255.
	assert.Contains(t, []int{124, 143, 255}, out.ExitCode)
	assert.Less(t, time.Since(start), 5*time.Second)
	ps := run(t, r, "ps", "-o", "args")
	assert.NotContains(t, ps.Stdout, "sleep 4137", "the command is still running on the server")
}

func TestIntegrationMissingProgram(t *testing.T) {
	r, _ := openDemo(t)

	out := run(t, r, "wp-agent-no-such-program")

	assert.Equal(t, 127, out.ExitCode)
}

func TestIntegrationCloseLeavesNothing(t *testing.T) {
	r, tmp := openDemo(t)
	require.Zero(t, run(t, r, "true").ExitCode)
	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	require.Len(t, entries, 1, "one socket directory while open")

	require.NoError(t, r.Close())

	entries, err = os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assertNoSSHProcess(t, tmp)
}

func TestIntegrationCancelDuringCommandThenClose(t *testing.T) {
	r, tmp := openDemo(t)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(500 * time.Millisecond); cancel() }()

	_, err := r.Run(ctx, tools.Command{Argv: []string{"sleep", "4138"}, Timeout: 30 * time.Second})

	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, r.Close())
	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assertNoSSHProcess(t, tmp)
}

func TestIntegrationUnknownHost(t *testing.T) {
	demoEnv(t)
	r := sshexec.New("wp-agent-no-such-host")

	err := r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
}

// assertNoSSHProcess checks that no ssh process has a socket under tmp in its
// command line. The master shows it in its title.
func assertNoSSHProcess(t *testing.T, tmp string) {
	t.Helper()
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("pgrep is not installed")
	}
	assert.Eventually(t, func() bool {
		return exec.Command("pgrep", "-f", tmp).Run() != nil //nolint:gosec // A fixed program; tmp is a directory the test made.
	}, 5*time.Second, 100*time.Millisecond, "an ssh process for %s is still running", tmp)
}
