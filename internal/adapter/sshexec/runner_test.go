package sshexec

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

// testMaxOutput is the output limit of the tests' commands. The tools package
// always sets one, so the runners have no default.
const testMaxOutput = 1 << 20

// command returns a command with the limits the tools package would set.
func command(argv ...string) tools.Command {
	return tools.Command{Argv: argv, Timeout: 30 * time.Second, MaxOutput: testMaxOutput}
}

// stub is a fake ssh program. It records the arguments of every call and acts
// as the remote side too: it evaluates the command string with sh -c, the way
// a login shell does, so quoting is tested through the whole path.
type stub struct {
	dir string
	r   *Runner
}

// defaultRemote is the body of a healthy host.
const defaultRemote = `case $mode in
  master|check|exit) exit 0 ;;
  cmd) exec sh -c "$cmd" ;;
esac`

// stubSSH writes a fake ssh. body runs after the call was recorded, with $mode
// set to master, check, exit or cmd, and $cmd set to the command string. The
// host has a timeout utility, unless the test removes the shim.
func stubSSH(t *testing.T, body string) *stub {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub ssh is a shell script")
	}
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "calls"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "remote"), 0o700))
	shim := "#!/bin/sh\nshift\nexec \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "remote", "timeout"), []byte(shim), 0o755)) //nolint:gosec // A test stub must be executable.

	script := `#!/bin/sh
dir='` + dir + `'
n=$(ls "$dir/calls" | wc -l | tr -d ' ')
for a in "$@"; do printf '%s\0' "$a"; done > "$dir/calls/$((n + 1))"
mode=cmd
cmd=
seen=
for a in "$@"; do
  if [ -n "$seen" ]; then
    # After "--" come the host and the command.
    if [ "$seen" = 1 ]; then seen=2; else cmd=$a; fi
    continue
  fi
  case $a in
    -M) mode=master ;;
    check) [ "$prev" = -O ] && mode=check ;;
    exit) [ "$prev" = -O ] && mode=exit ;;
    --) seen=1 ;;
  esac
  prev=$a
done
PATH="$dir/remote:$PATH"
` + body + "\n"
	bin := filepath.Join(dir, "ssh")
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755)) //nolint:gosec // A test stub must be executable.
	r := New("example-host", nil)
	r.binary = bin
	r.openTimeout = 10 * time.Second
	t.Cleanup(func() { _ = r.Close() })
	return &stub{dir: dir, r: r}
}

// calls returns the arguments of every ssh call so far.
func (s *stub) calls(t *testing.T) [][]string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.dir, "calls"))
	require.NoError(t, err)
	var all [][]string
	for i := range entries {
		b, err := os.ReadFile(filepath.Join(s.dir, "calls", strconv.Itoa(i+1))) //nolint:gosec // The path is in the test's own temp directory.
		require.NoError(t, err)
		all = append(all, strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"))
	}
	return all
}

func (s *stub) lastCall(t *testing.T) []string {
	t.Helper()
	all := s.calls(t)
	require.NotEmpty(t, all)
	return all[len(all)-1]
}

// controlPath finds the control socket in the recorded calls.
func (s *stub) controlPath(t *testing.T) string {
	t.Helper()
	for _, call := range s.calls(t) {
		for _, a := range call {
			if p, ok := strings.CutPrefix(a, "ControlPath="); ok {
				return p
			}
		}
	}
	t.Fatal("no call had a ControlPath")
	return ""
}

// withMarker returns the command string that runs line: the connection's
// marker on stdout and stderr, then line and the exit suffix.
func (s *stub) withMarker(line string) string {
	m := "'" + s.r.marker + "'"
	return `'printf' '%s\n' ` + m + `; 'printf' '%s\n' ` + m + ` >&2; ` + line + "; exit $?"
}

func open(t *testing.T, body string) *stub {
	t.Helper()
	s := stubSSH(t, body)
	require.NoError(t, s.r.Open(t.Context()))
	return s
}

func TestOpenStartsMasterWithTheFullOptionSet(t *testing.T) {
	s := stubSSH(t, defaultRemote)

	require.NoError(t, s.r.Open(t.Context()))

	cp := s.controlPath(t)
	assert.Equal(t, []string{
		"-M", "-N", "-f", "-T",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none",
		"-o", "LogLevel=ERROR", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
		"-o", "ControlPersist=900", "-o", "ControlPath=" + cp,
		"--", "example-host",
	}, s.calls(t)[0])
}

// TestSSHNeverGetsTheSecrets checks every kind of ssh call: a SendEnv in the
// user's configuration would send these variables to the host.
func TestSSHNeverGetsTheSecrets(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-example-key")
	t.Setenv("WP_AGENT_TEST_VALUE", "x")
	t.Setenv("ACME_PASSWORD", "example-password")
	t.Setenv("ACME_UNRELATED", "kept")
	// A command that ends with 255 makes the runner check the master.
	s := stubSSH(t, `env > "$dir/env-$mode-$n"
case $mode in
  master|check|exit) exit 0 ;;
  cmd) case $cmd in *"'die'"*) exit 255 ;; esac; exec sh -c "$cmd" ;;
esac`)
	s.r.secretEnv = []string{"ACME_PASSWORD"}

	require.NoError(t, s.r.Open(t.Context()))
	_, err := s.r.Run(t.Context(), command("die"))
	require.NoError(t, err)
	require.NoError(t, s.r.Close())

	files, err := filepath.Glob(filepath.Join(s.dir, "env-*"))
	require.NoError(t, err)
	var modes []string
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // The path is in the test's own temp directory.
		require.NoError(t, err)
		env := string(b)
		for _, gone := range []string{"ANTHROPIC_API_KEY=", "WP_AGENT_TEST_VALUE=", "ACME_PASSWORD="} {
			assert.NotContains(t, env, gone, filepath.Base(f))
		}
		assert.Contains(t, env, "ACME_UNRELATED=kept", filepath.Base(f))
		modes = append(modes, strings.Split(filepath.Base(f), "-")[1])
	}
	for _, mode := range []string{"master", "cmd", "check", "exit"} {
		assert.Contains(t, modes, mode, "no %s call was checked", mode)
	}
}

func TestEveryCallHasTheSafeOptions(t *testing.T) {
	s := open(t, defaultRemote)
	_, err := s.r.Run(t.Context(), command("wp", "x"))
	require.NoError(t, err)
	require.NoError(t, s.r.Close())

	calls := s.calls(t)
	require.GreaterOrEqual(t, len(calls), 5)
	for _, call := range calls {
		for _, opt := range []string{"BatchMode=yes", "ForwardAgent=no", "ClearAllForwardings=yes", "RemoteCommand=none", "LogLevel=ERROR", "ServerAliveInterval=15", "ServerAliveCountMax=2"} {
			assert.Contains(t, call, opt, "call %v", call)
		}
		assert.Contains(t, call, "--", "call %v", call)
	}
}

func TestRunUsesTheMasterAndOneQuotedString(t *testing.T) {
	s := open(t, defaultRemote)
	cp := s.controlPath(t)

	out, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"printf", "%s", "a b"}, Timeout: 30 * time.Second, MaxOutput: testMaxOutput})

	require.NoError(t, err)
	assert.Equal(t, "a b", out.Stdout)
	assert.Equal(t, []string{
		"-T",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none",
		"-o", "LogLevel=ERROR", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
		"-o", "ControlMaster=no", "-o", "ControlPath=" + cp, "-o", "ProxyCommand=false",
		"--", "example-host",
		s.withMarker(`'timeout' '30' 'printf' '%s' 'a b'`),
	}, s.lastCall(t))
}

func TestRunHostileArgumentsArriveUnchanged(t *testing.T) {
	s := open(t, defaultRemote)
	for _, arg := range hostile {
		// The shell's own printf echoes the argument. The printf program
		// can't be trusted to: uutils coreutils (Ubuntu 26.04) drops a "--"
		// that comes right after the format, so "--" would look mangled.
		// "$#" proves that one argument arrived: an empty one dropped on the
		// way would still print as an empty string.
		out, err := s.r.Run(t.Context(), command("sh", "-c", `printf '%s:%s' "$#" "$1"`, "sh", arg))

		require.NoError(t, err, "arg %q", arg)
		assert.Equal(t, "1:"+arg, out.Stdout)
	}
}

func TestRunBeforeOpenIsAnError(t *testing.T) {
	s := stubSSH(t, defaultRemote)

	_, err := s.r.Run(t.Context(), command("wp", "x"))

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Empty(t, s.calls(t), "ssh must not run")
}

func TestRunRejectsBadCommandsWithoutRunningAnything(t *testing.T) {
	s := open(t, defaultRemote)
	before := len(s.calls(t))

	for name, argv := range map[string][]string{"empty": nil, "NUL": {"wp", "a\x00b"}} {
		t.Run(name, func(t *testing.T) {
			_, err := s.r.Run(t.Context(), command(argv...))

			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
		})
	}
	assert.Len(t, s.calls(t), before)
}

func TestOpenChecksQuotingBeforeDetectingTimeout(t *testing.T) {
	s := open(t, defaultRemote)

	calls := s.calls(t)
	require.Len(t, calls, 3)
	assert.Contains(t, calls[1][len(calls[1])-1], "'printf' '%s' ")
	assert.Equal(t, s.withMarker(`'timeout' '5' 'true'`), calls[2][len(calls[2])-1])
}

func TestOpenAcceptsLoginBannerBeforeTheProbe(t *testing.T) {
	s := stubSSH(t, `if [ "$mode" = cmd ]; then echo 'Welcome to the host. Last login: today'; fi
`+defaultRemote)

	require.NoError(t, s.r.Open(t.Context()))
}

// bannerRemote is a healthy host whose login prints a banner on both streams
// before every command. The file "banner" in the stub's directory, when the
// test writes one, is printed too.
const bannerRemote = `if [ "$mode" = cmd ]; then
  echo 'Welcome to acme hosting. Last login: today'
  echo 'acme hosting: maintenance on Sunday' >&2
  [ ! -f "$dir/banner" ] || { cat "$dir/banner"; cat "$dir/banner" >&2; }
fi
` + defaultRemote

func TestRunDropsLoginBanners(t *testing.T) {
	s := open(t, bannerRemote)

	out, err := s.r.Run(t.Context(), command("sh", "-c", `printf 'out\nput'; printf 'err' >&2; exit 3`))

	require.NoError(t, err)
	assert.Equal(t, tools.Output{Stdout: "out\nput", Stderr: "err", ExitCode: 3}, out)
}

func TestRunDropsBannersThatResembleTheMarker(t *testing.T) {
	s := open(t, bannerRemote)
	m := s.r.marker
	require.Len(t, m, len("wp-agent-")+26, "Open picks a marker")
	like := strings.Join([]string{
		m[:len(m)-1], // the marker cut short
		m + "x",      // the marker with more on its line
		"wp-agent-" + strings.Repeat("A", len(m)-len("wp-agent-")), // another marker
		"x" + m[:len(m)-1],
	}, "\n")
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, "banner"), []byte(like+"\n"), 0o600))

	out, err := s.r.Run(t.Context(), command("printf", "%s", "a b"))

	require.NoError(t, err)
	assert.Equal(t, "a b", out.Stdout)
	assert.Empty(t, out.Stderr)
}

func TestRunEachConnectionHasItsOwnMarker(t *testing.T) {
	a, b := open(t, defaultRemote), open(t, defaultRemote)

	assert.Regexp(t, `^wp-agent-[A-Z2-7]{26}$`, a.r.marker)
	assert.NotEqual(t, a.r.marker, b.r.marker)
	assert.Contains(t, a.lastCall(t)[len(a.lastCall(t))-1], a.r.marker)
}

// TestRunKeepsAStreamWithoutTheMarker: the command didn't start, so what is
// there comes from ssh or the login, and the user needs it.
func TestRunKeepsAStreamWithoutTheMarker(t *testing.T) {
	s := open(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) case $cmd in *"'refused'"*) echo 'Welcome'; echo 'This account is not available' >&2; exit 1 ;; esac
       exec sh -c "$cmd" ;;
esac`)

	out, err := s.r.Run(t.Context(), command("refused"))

	require.NoError(t, err)
	assert.Equal(t, tools.Output{Stdout: "Welcome\n", Stderr: "This account is not available\n", ExitCode: 1}, out)
}

func TestRunOutputOverTheLimitWithABannerFails(t *testing.T) {
	s := open(t, bannerRemote)

	_, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"sh", "-c", "yes x | head -c 1001"}, MaxOutput: 1000, Timeout: 10 * time.Second})

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "larger than the limit")
}

func TestRunMarkerDoesntCountTowardsTheLimit(t *testing.T) {
	s := open(t, defaultRemote)

	out, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"sh", "-c", "yes x | head -c 1000"}, MaxOutput: 1000, Timeout: 10 * time.Second})

	require.NoError(t, err)
	assert.Len(t, out.Stdout, 1000)
}

func TestOpenRejectsAShellThatManglesQuotes(t *testing.T) {
	// fish reads \\ and \' inside single quotes as escapes.
	s := stubSSH(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) fixed=$(printf '%s' "$cmd" | sed 's/\\\\/\\/g'); exec sh -c "$fixed" ;;
esac`)

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "not POSIX-compatible")
	assert.Contains(t, err.Error(), "won't run commands")
	assert.NoDirExists(t, filepath.Dir(s.controlPath(t)))
	_, runErr := s.r.Run(t.Context(), command("wp", "x"))
	assert.Error(t, runErr, "Run must not work after a failed Open")
}

func TestOpenRejectsAShellWhoseProbeFails(t *testing.T) {
	s := stubSSH(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) echo "syntax error" >&2; exit 1 ;;
esac`)

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not POSIX-compatible")
	assert.NoDirExists(t, filepath.Dir(s.controlPath(t)))
}

func TestOpenDetectsTimeoutUtility(t *testing.T) {
	s := open(t, defaultRemote)

	_, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"wp", "x"}, Timeout: 90 * time.Second, MaxOutput: testMaxOutput})

	require.NoError(t, err)
	assert.Equal(t, s.withMarker(`'timeout' '90' 'wp' 'x'`), s.lastCall(t)[len(s.lastCall(t))-1])
	assert.True(t, s.r.HasTimeout())
}

func TestOpenWithoutTimeoutUtility(t *testing.T) {
	s := stubSSH(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) exec sh -c "$cmd" ;;
esac`)
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, "remote", "timeout"), []byte("#!/bin/sh\nexit 127\n"), 0o755)) //nolint:gosec // A test stub must be executable.
	require.NoError(t, s.r.Open(t.Context()))

	_, err := s.r.Run(t.Context(), command("wp", "x"))

	require.NoError(t, err)
	assert.Equal(t, s.withMarker(`'wp' 'x'`), s.lastCall(t)[len(s.lastCall(t))-1])
	assert.False(t, s.r.HasTimeout())
}

func TestOpenDirectoryIsPrivate(t *testing.T) {
	s := open(t, defaultRemote)

	info, err := os.Stat(filepath.Dir(s.controlPath(t)))

	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
}

func TestOpenFallsBackToTmpForLongTempDirs(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("d", 80))
	t.Setenv("TMPDIR", long)
	s := stubSSH(t, defaultRemote)

	require.NoError(t, s.r.Open(t.Context()))

	cp := s.controlPath(t)
	assert.True(t, strings.HasPrefix(cp, "/tmp/"), cp)
	assert.LessOrEqual(t, len(cp), 80)
}

func TestCloseExitsMasterAndRemovesDirectory(t *testing.T) {
	s := open(t, defaultRemote)
	dir := filepath.Dir(s.controlPath(t))

	require.NoError(t, s.r.Close())

	last := s.lastCall(t)
	assert.Equal(t, []string{"-O", "exit"}, last[:2])
	assert.Contains(t, last, "ControlPath="+filepath.Join(dir, "s"))
	assert.NoDirExists(t, dir)
	n := len(s.calls(t))
	require.NoError(t, s.r.Close(), "a second Close is safe")
	assert.Len(t, s.calls(t), n)
}

func TestCloseWithoutOpen(t *testing.T) {
	s := stubSSH(t, defaultRemote)

	require.NoError(t, s.r.Close())
	assert.Empty(t, s.calls(t))
}

func TestCloseWorksAfterTheRunWasCancelled(t *testing.T) {
	s := open(t, defaultRemote)
	dir := filepath.Dir(s.controlPath(t))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := s.r.Run(ctx, command("wp", "x"))
	require.Error(t, err)

	require.NoError(t, s.r.Close())
	assert.NoDirExists(t, dir)
	assert.Equal(t, []string{"-O", "exit"}, s.lastCall(t)[:2])
}

func TestOpenConnectionProblems(t *testing.T) {
	tests := []struct {
		name, stderr, hint string
	}{
		{"permission denied", "user@example-host: Permission denied (publickey).", "ssh-agent"},
		{"host key", "Host key verification failed.", `ssh example-host`},
		{"resolve", "ssh: Could not resolve hostname example-host: Name or service not known", "ssh.host"},
		{"other", "ssh: connect to host example-host port 22: Connection refused", `Try "ssh example-host" by hand`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := stubSSH(t, `if [ "$mode" = master ]; then printf '%s\n' 'warning: noise' '`+tt.stderr+`' >&2; exit 255; fi
exit 0`)

			err := s.r.Open(t.Context())

			require.Error(t, err)
			assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
			assert.Contains(t, err.Error(), tt.hint)
			assert.Contains(t, err.Error(), tt.stderr, "the last line of ssh's stderr")
			assert.NotContains(t, err.Error(), "noise")
			assert.NoDirExists(t, filepath.Dir(s.controlPath(t)))
		})
	}
}

func TestOpenMasterNotReadyInTime(t *testing.T) {
	s := stubSSH(t, `if [ "$mode" = master ]; then exec sleep 5; fi
exit 0`)
	s.r.openTimeout = 100 * time.Millisecond

	start := time.Now()
	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	assert.Less(t, time.Since(start), 3*time.Second)
	assert.NoDirExists(t, filepath.Dir(s.controlPath(t)))
}

func TestOpenSshMissing(t *testing.T) {
	r := New("example-host", nil)
	r.binary = "wp-agent-no-such-ssh"

	err := r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "PATH")
	assert.NoError(t, r.Close())
}

func TestOpenCancelledLeavesNothing(t *testing.T) {
	s := stubSSH(t, `if [ "$mode" = master ]; then exec sleep 5; fi
exit 0`)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()

	err := s.r.Open(ctx)

	require.Error(t, err)
	assert.NotEqual(t, domain.KindConnectionLost, domain.KindOf(err), "a cancelled run is not a lost connection")
	assert.NoDirExists(t, filepath.Dir(s.controlPath(t)))
}

func TestOpenTwice(t *testing.T) {
	s := open(t, defaultRemote)
	dir := filepath.Dir(s.controlPath(t))

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.DirExists(t, dir, "the open connection must survive")
	_, err = s.r.Run(t.Context(), command("true"))
	assert.NoError(t, err)
}

func TestInvalidHosts(t *testing.T) {
	for _, host := range []string{
		"", "-oProxyCommand=id", "--", "a b", "a\tb", "a\nb", "a\x01b", "a\u00a0b",
		"user@-oProxyCommand=x", "$(id)", "`id`", "x;id", "a|b", "é", "user@é", "user@", "@host", "-u@host", "user@a%h", "a'b", "a\"b", "a\\b", "a*", "host/x",
	} {
		t.Run(host, func(t *testing.T) {
			s := stubSSH(t, defaultRemote)
			s.r.host = host

			err := s.r.Open(t.Context())

			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
			assert.Empty(t, s.calls(t), "ssh must not run")
			_, err = s.r.Run(t.Context(), command("wp", "x"))
			assert.Error(t, err)
		})
	}
}

func TestExit255WithLiveMasterIsTheCommandsOwnCode(t *testing.T) {
	s := open(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) case $cmd in *"'die'"*) echo 'PHP exited' >&2; exit 255 ;; esac; exec sh -c "$cmd" ;;
esac`)

	out, err := s.r.Run(t.Context(), command("die"))

	require.NoError(t, err)
	assert.Equal(t, 255, out.ExitCode)
	assert.Equal(t, "PHP exited\n", out.Stderr)
	assert.Equal(t, []string{"-O", "check"}, s.lastCall(t)[:2])
}

func TestExit255WithDeadMasterIsConnectionLost(t *testing.T) {
	s := open(t, `case $mode in
  master|exit) exit 0 ;;
  check) echo 'Control socket connect: No such file or directory' >&2; exit 255 ;;
  cmd) case $cmd in *"'die'"*) echo 'client_loop: send disconnect: Broken pipe' >&2; exit 255 ;; esac; exec sh -c "$cmd" ;;
esac`)

	_, err := s.r.Run(t.Context(), command("die"))

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	assert.Contains(t, err.Error(), "client_loop: send disconnect")
}

func TestOtherExitCodesNeverCheckTheMaster(t *testing.T) {
	s := open(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) case $cmd in *"'fail'"*) exit 137 ;; esac; exec sh -c "$cmd" ;;
esac`)
	before := len(s.calls(t))

	out, err := s.r.Run(t.Context(), command("fail"))

	require.NoError(t, err)
	assert.Equal(t, 137, out.ExitCode)
	assert.Len(t, s.calls(t), before+1)
}

func TestWindowsUsesNoMultiplexing(t *testing.T) {
	s := stubSSH(t, defaultRemote)
	s.r.goos = "windows"

	require.NoError(t, s.r.Open(t.Context()))
	_, err := s.r.Run(t.Context(), command("wp", "x"))
	require.NoError(t, err)
	require.NoError(t, s.r.Close())

	for _, call := range s.calls(t) {
		for _, a := range call {
			assert.NotContains(t, a, "Control", "call %v", call)
			assert.NotContains(t, a, "ProxyCommand", "call %v", call)
			assert.NotContains(t, []string{"-M", "-f", "-N", "-O"}, a)
		}
	}
	assert.Len(t, s.calls(t), 3, "probe, timeout check and the command; no master and no exit")
}

func TestWindowsExit255(t *testing.T) {
	tests := []struct {
		name, stderr string
		lost         bool
	}{
		{"ssh message", "ssh: connect to host example-host port 22: Connection refused", true},
		{"permission", "user@example-host: Permission denied (publickey).", true},
		{"remote command", "PHP Fatal error: whatever", false},
		{"mentions ssh later", "Error: could not run ssh: connect to host", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := stubSSH(t, `case $mode in
  cmd) case $cmd in *"'die'"*) echo '`+tt.stderr+`' >&2; exit 255 ;; esac; exec sh -c "$cmd" ;;
esac`)
			s.r.goos = "windows"
			require.NoError(t, s.r.Open(t.Context()))

			out, err := s.r.Run(t.Context(), command("die"))

			if tt.lost {
				assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 255, out.ExitCode)
		})
	}
}

func TestRunLocalDeadlineIsTimeout(t *testing.T) {
	s := open(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) case $cmd in *"'slow'"*) exec sleep 5 ;; esac; exec sh -c "$cmd" ;;
esac`)
	s.r.graceTime = 50 * time.Millisecond

	start := time.Now()
	_, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"slow"}, Timeout: 50 * time.Millisecond, MaxOutput: testMaxOutput})

	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunOutputOverLimitFails(t *testing.T) {
	s := open(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) case $cmd in *"'big'"*) exec yes x ;; esac; exec sh -c "$cmd" ;;
esac`)

	_, err := s.r.Run(t.Context(), tools.Command{Argv: []string{"big"}, MaxOutput: 1000, Timeout: 10 * time.Second})

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "larger than the limit")
}

func TestRunReportsRemoteSignalsAsExitCodes(t *testing.T) {
	s := open(t, defaultRemote)
	tests := []struct {
		name   string
		script string
		code   int
	}{
		{"SIGKILL", "kill -9 $$", 137},
		{"SIGTERM", "kill -TERM $$", 143},
		{"ordinary code", "exit 3", 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := s.r.Run(t.Context(), command("sh", "-c", tt.script))

			require.NoError(t, err)
			assert.Equal(t, tt.code, out.ExitCode)
		})
	}
}

func TestEveryCommandStringEndsWithTheExitSuffix(t *testing.T) {
	s := open(t, defaultRemote)
	_, err := s.r.Run(t.Context(), command("wp", "x"))
	require.NoError(t, err)

	for _, call := range s.calls(t)[1:] {
		assert.True(t, strings.HasSuffix(call[len(call)-1], "; exit $?"), "call %v", call)
	}
}

func TestValidHosts(t *testing.T) {
	for _, host := range []string{"staging", "deploy@example.com", "me@example.com@host.example.com", "user@::1", "web_1.example.com", "ops+ci@10.0.0.1"} {
		t.Run(host, func(t *testing.T) {
			s := stubSSH(t, defaultRemote)
			s.r.host = host

			require.NoError(t, s.r.Open(t.Context()))
			assert.Contains(t, s.lastCall(t), host)
		})
	}
}

func TestInvalidHostMessageMentionsAliases(t *testing.T) {
	s := stubSSH(t, defaultRemote)
	s.r.host = "a b"

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "~/.ssh/config")
}

func TestOpenFallsBackToTmpForUnsafeTempDirs(t *testing.T) {
	for _, dir := range []string{"/var/with space", "/var/50%", "/var/x$y", "/var/é"} {
		t.Run(dir, func(t *testing.T) {
			s := stubSSH(t, defaultRemote)
			t.Setenv("TMPDIR", dir)

			require.NoError(t, s.r.Open(t.Context()))

			assert.True(t, strings.HasPrefix(s.controlPath(t), "/tmp/"), s.controlPath(t))
		})
	}
}

func TestOpenQuotingCheckFailureShowsWhatTheHostPrinted(t *testing.T) {
	s := stubSSH(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) echo 'This account has no shell access.'; exit 1 ;;
esac`)

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "exit code 1")
	assert.Contains(t, err.Error(), "This account has no shell access.")
	assert.Contains(t, err.Error(), "not POSIX-compatible")
	assert.Contains(t, err.Error(), "shell access")
}

func TestOpenQuotingCheckFailureCutsLongOutput(t *testing.T) {
	s := stubSSH(t, `case $mode in
  master|check|exit) exit 0 ;;
  cmd) printf 'x%.0s' $(seq 1 1000); echo; exit 1 ;;
esac`)

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Less(t, len(err.Error()), 900)
}

// A secret must be masked before the line is cut, and the host stays readable,
// even when it looks like an email address.
func TestOpenMasksTheLineItQuotes(t *testing.T) {
	const secret = "Zq7Xv9Kw3Bt5Nm2Hj8" //nolint:gosec // Made up.
	for _, mode := range []string{"master", "cmd"} {
		for _, pad := range []int{0, 240, 250, 255} {
			s := stubSSH(t, `if [ "$mode" = `+mode+` ]; then
  printf 'deploy@example.com: %0`+strconv.Itoa(pad)+`d mysql://root:`+secret+`@db/wp' 0 >&2; exit `+map[string]string{"master": "255", "cmd": "1"}[mode]+`
fi
exit 0`)

			err := s.r.Open(t.Context())

			require.Error(t, err)
			assert.Contains(t, err.Error(), "deploy@example.com: 0")
			assert.NotContains(t, err.Error(), secret[:4], "%s, %d", mode, pad)
		}
	}
}

func TestOpenBadConfigurationOptionHint(t *testing.T) {
	s := stubSSH(t, `if [ "$mode" = master ]; then echo 'command-line: line 0: Bad configuration option: clearallforwardings' >&2; exit 255; fi
exit 0`)

	err := s.r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	assert.Contains(t, err.Error(), "OpenSSH 7.6")
}

func TestWindowsExit255ConnectionDropsAtTheEnd(t *testing.T) {
	tests := []struct {
		name, stderr string
		lost         bool
	}{
		{"closed by remote host after output", "partial output\nConnection to example-host closed by remote host.", true},
		{"refused alone", "Connection refused", false},
		{"refused printed by a program", "Connection refused: the API is down", false},
		{"closed text in the middle", "Connection to example-host closed by remote host.\nthe program went on", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errFile := filepath.Join(t.TempDir(), "stderr")
			require.NoError(t, os.WriteFile(errFile, []byte(tt.stderr+"\n"), 0o600))
			s := stubSSH(t, `case $mode in
  cmd) case $cmd in *"'die'"*) cat '`+errFile+`' >&2; exit 255 ;; esac; exec sh -c "$cmd" ;;
esac`)
			s.r.goos = "windows"
			require.NoError(t, s.r.Open(t.Context()))

			out, err := s.r.Run(t.Context(), command("die"))

			if tt.lost {
				assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 255, out.ExitCode)
		})
	}
}
