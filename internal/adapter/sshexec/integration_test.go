//go:build integration

package sshexec_test

import (
	"context"
	"net"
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
	"github.com/arielcr/wp-agent/internal/testenv"
	"github.com/arielcr/wp-agent/internal/tools"
)

const (
	demoHost = "wp-agent-demo"
	demoAddr = "127.0.0.1:2222"
	// bannerHost is the same account as demoHost, but its shell prints a
	// banner on stdout and stderr before every command.
	bannerHost = "wpbanner@wp-agent-demo"
)

// testMaxOutput is the output limit of the tests' commands. The tools package
// always sets one, so the runners have no default.
const testMaxOutput = 1 << 20

// command returns a command with the limits the tools package would set.
func command(argv ...string) tools.Command {
	return tools.Command{Argv: argv, Timeout: 30 * time.Second, MaxOutput: testMaxOutput}
}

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
		testenv.Unavailable(t, "ssh is not installed")
	}
	_, file, _, _ := runtime.Caller(0)
	config := filepath.Join(filepath.Dir(file), "..", "..", "..", "demo", ".ssh", "config")
	if _, err := os.Stat(config); err != nil {
		testenv.Unavailable(t, "the demo SSH keys do not exist: run `make demo-up demo-ssh-up`")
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
	return openDemoAs(t, demoHost)
}

// openDemoAs is openDemo for another host of the demo, such as bannerHost.
func openDemoAs(t *testing.T, host string) (r *sshexec.Runner, tmp string) {
	t.Helper()
	tmp = demoEnv(t)
	// Skip only when nothing listens. If the server answers, Open must work,
	// or a broken option would hide behind a skipped test.
	conn, err := net.DialTimeout("tcp", demoAddr, time.Second)
	if err != nil {
		testenv.Unavailable(t, "the demo SSH server is not running (%v): run `make demo-up demo-ssh-up`", err)
	}
	_ = conn.Close()
	r = sshexec.New(host, nil)
	require.NoError(t, r.Open(t.Context()), "if wpbanner is unknown, rebuild the server: make demo-ssh-up")
	t.Cleanup(func() { _ = r.Close() })
	return r, tmp
}

func run(t *testing.T, r *sshexec.Runner, argv ...string) tools.Output {
	t.Helper()
	out, err := r.Run(t.Context(), command(argv...))
	require.NoError(t, err)
	return out
}

func TestIntegrationWPCLIInfo(t *testing.T) {
	r, _ := openDemo(t)

	out := run(t, r, "wp", "cli", "version")

	assert.Zero(t, out.ExitCode, out.Stderr)
	assert.Contains(t, out.Stdout, "WP-CLI")
}

// TestIntegrationHostileArgumentsArriveUnchanged sends every hostile input
// through the demo's SSH server and login shell, with the plain account and
// with the one whose shell prints a banner. "$#" proves that exactly one
// argument arrived, and the shell's own printf echoes it.
func TestIntegrationHostileArgumentsArriveUnchanged(t *testing.T) {
	long := "two  spaces \"double\" 'single' $(id) ; | * `id` \\ \\' end\\\nline2"
	args := append([]string{long}, sshexec.Hostile...)
	for _, host := range []string{demoHost, bannerHost} {
		t.Run(host, func(t *testing.T) {
			r, _ := openDemoAs(t, host)
			for _, arg := range args {
				t.Run(arg, func(t *testing.T) {
					out := run(t, r, "sh", "-c", `printf '%s:%s' "$#" "$1"`, "sh", arg)

					assert.Zero(t, out.ExitCode, out.Stderr)
					assert.Equal(t, "1:"+arg, out.Stdout)
				})
			}
		})
	}
}

// TestIntegrationLoginBannerIsDropped audits nothing: it checks that the
// banner of the account's shell reaches neither stream of a command.
func TestIntegrationLoginBannerIsDropped(t *testing.T) {
	r, _ := openDemoAs(t, bannerHost)
	arg := "two  spaces \"double\" 'single' $(id) ; | * `id` \\ \\' end\\\nline2"

	out := run(t, r, "sh", "-c", `printf '%s' "$1"; printf 'to stderr' >&2; exit 3`, "sh", arg)

	assert.Equal(t, tools.Output{Stdout: arg, Stderr: "to stderr", ExitCode: 3}, out)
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

	assert.Equal(t, 137, out.ExitCode)
	assert.Zero(t, run(t, r, "true").ExitCode, "the connection must still work")
}

func TestIntegrationTimedOutCommandIsNotLeftRunning(t *testing.T) {
	r, _ := openDemo(t)

	start := time.Now()
	out, err := r.Run(t.Context(), tools.Command{Argv: []string{"sleep", "4137"}, Timeout: time.Second, MaxOutput: testMaxOutput})

	require.NoError(t, err)
	assert.Contains(t, []int{124, 143}, out.ExitCode)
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

	_, err := r.Run(ctx, tools.Command{Argv: []string{"sleep", "4138"}, Timeout: 30 * time.Second, MaxOutput: testMaxOutput})

	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, r.Close())
	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assertNoSSHProcess(t, tmp)
}

func TestIntegrationUnknownHost(t *testing.T) {
	demoEnv(t)
	r := sshexec.New("wp-agent-no-such-host", nil)

	err := r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
}

// assertNoSSHProcess checks that no ssh process has a socket under tmp in its
// command line. The master shows it in its title.
func assertNoSSHProcess(t *testing.T, tmp string) {
	t.Helper()
	if _, err := exec.LookPath("pgrep"); err != nil {
		testenv.Unavailable(t, "pgrep is not installed")
	}
	assert.Eventually(t, func() bool {
		return exec.Command("pgrep", "-f", tmp).Run() != nil //nolint:gosec // A fixed program; tmp is a directory the test made.
	}, 5*time.Second, 100*time.Millisecond, "an ssh process for %s is still running", tmp)
}

// masterSocket finds the control socket of the one open connection in tmp.
func masterSocket(t *testing.T, tmp string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(tmp, "w-*", "s"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	return matches[0]
}

func TestIntegrationEndedMasterIsConnectionLostAndNothingRuns(t *testing.T) {
	r, tmp := openDemo(t)
	marker := "/tmp/wpa-it-marker-" + filepath.Base(tmp)
	require.Zero(t, run(t, r, "rm", "-f", marker).ExitCode)
	// End the master behind the runner's back.
	end := exec.CommandContext( //nolint:gosec // A fixed program; the socket is in the test's own directory.
		t.Context(), "ssh", "-O", "exit", "-o", "ControlPath="+masterSocket(t, tmp), "--", demoHost)
	require.NoError(t, end.Run())

	_, err := r.Run(t.Context(), command("touch", marker))

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	other := sshexec.New(demoHost, nil)
	require.NoError(t, other.Open(t.Context()))
	t.Cleanup(func() { _ = other.Close() })
	assert.Equal(t, 1, run(t, other, "test", "-e", marker).ExitCode, "the command must not have run")
}

func TestIntegrationOwn255WithLiveMasterComesBack(t *testing.T) {
	r, _ := openDemo(t)

	out := run(t, r, "sh", "-c", "echo 'PHP Fatal error: x' >&2; exit 255")

	assert.Equal(t, 255, out.ExitCode)
	assert.Contains(t, out.Stderr, "PHP Fatal error: x")
}
