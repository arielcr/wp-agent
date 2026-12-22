package dockerexec

import (
	"os"
	"path/filepath"
	"runtime"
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

// stubDocker writes a fake docker executable that records its arguments, one
// per line, in the returned file and then runs body.
func stubDocker(t *testing.T, body string) (r *Runner, argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub docker is a shell script")
	}
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\n" + body + "\n"
	bin := filepath.Join(dir, "docker")
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755)) //nolint:gosec // A test stub must be executable.
	r = New("wp-cli", nil)
	r.binary = bin
	return r, argsFile
}

func recordedArgs(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file) //nolint:gosec // The path is in the test's own temp directory.
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func TestRunPassesArgumentsUntouched(t *testing.T) {
	r, argsFile := stubDocker(t, `printf 'out'; printf 'err' >&2; exit 2`)
	argv := []string{"wp", "plugin", "list", `a b "c" 'd' $(id) ; | *`}

	out, err := r.Run(t.Context(), tools.Command{Argv: argv, Timeout: time.Second, MaxOutput: testMaxOutput})

	require.NoError(t, err)
	assert.Equal(t, tools.Output{Stdout: "out", Stderr: "err", ExitCode: 2}, out)
	assert.Equal(t, append([]string{"exec", "wp-cli"}, argv...), recordedArgs(t, argsFile))
}

func TestDockerNeverGetsTheSecrets(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-example-key")
	t.Setenv("WP_AGENT_TEST_VALUE", "x")
	t.Setenv("ACME_PASSWORD", "example-password")
	t.Setenv("ACME_UNRELATED", "kept")
	stub, argsFile := stubDocker(t, `env > "${0%/docker}/env"; exit 0`)
	r := New("wp-cli", []string{"ACME_PASSWORD"})
	r.binary = stub.binary

	require.NoError(t, r.Open(t.Context()))
	_, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp", "x"}, Timeout: time.Second, MaxOutput: testMaxOutput})
	require.NoError(t, err)

	b, err := os.ReadFile(filepath.Join(filepath.Dir(argsFile), "env")) //nolint:gosec // The path is in the test's own temp directory.
	require.NoError(t, err)
	env := string(b)
	for _, gone := range []string{"ANTHROPIC_API_KEY=", "WP_AGENT_TEST_VALUE=", "ACME_PASSWORD="} {
		assert.NotContains(t, env, gone)
	}
	assert.Contains(t, env, "ACME_UNRELATED=kept")
}

func TestRunBeforeOpenHasNoRemoteTimeout(t *testing.T) {
	r, argsFile := stubDocker(t, `echo ok`)

	_, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp", "core", "version"}, Timeout: 30 * time.Second, MaxOutput: testMaxOutput})

	require.NoError(t, err)
	assert.Equal(t, []string{"exec", "wp-cli", "wp", "core", "version"}, recordedArgs(t, argsFile))
}

func TestOpenDetectsTimeoutUtility(t *testing.T) {
	r, argsFile := stubDocker(t, `exit 0`)

	require.NoError(t, r.Open(t.Context()))
	assert.Equal(t, []string{"exec", "wp-cli", "timeout", "5", "true"}, recordedArgs(t, argsFile))
	assert.True(t, r.HasTimeout())

	_, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp", "x"}, Timeout: 30 * time.Second, MaxOutput: testMaxOutput})
	require.NoError(t, err)
	assert.Equal(t, []string{"exec", "wp-cli", "timeout", "30", "wp", "x"}, recordedArgs(t, argsFile))
}

func TestOpenWithoutTimeoutUtility(t *testing.T) {
	for _, code := range []string{"126", "127"} {
		t.Run(code, func(t *testing.T) {
			r, argsFile := stubDocker(t, `if [ "$3" = timeout ]; then
  echo 'OCI runtime exec failed: exec failed: unable to start container process: exec: "timeout": executable file not found in $PATH: unknown' >&2
  exit `+code+`
fi`)

			require.NoError(t, r.Open(t.Context()))
			_, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp", "x"}, Timeout: 30 * time.Second, MaxOutput: testMaxOutput})

			require.NoError(t, err)
			assert.Equal(t, []string{"exec", "wp-cli", "wp", "x"}, recordedArgs(t, argsFile))
			assert.False(t, r.HasTimeout())
		})
	}
}

func TestOpenConnectionProblems(t *testing.T) {
	tests := []struct {
		name, stderr string
	}{
		{"no such container", "Error response from daemon: No such container: wp-cli"},
		{"stopped container", "Error response from daemon: container abc is not running"},
		{"no daemon", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := stubDocker(t, "echo '"+tt.stderr+"' >&2\nexit 1")

			err := r.Open(t.Context())

			require.Error(t, err)
			assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
			assert.Contains(t, err.Error(), `"wp-cli"`)
			assert.Contains(t, err.Error(), "running")
		})
	}
}

func TestOpenDockerMissing(t *testing.T) {
	r := New("wp-cli", nil)
	r.binary = "wp-agent-no-such-docker"

	err := r.Open(t.Context())

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "PATH")
}

func TestRunDaemonErrorIsConnectionLost(t *testing.T) {
	r, _ := stubDocker(t, "echo 'Error response from daemon: No such container: wp-cli' >&2\nexit 1")

	_, err := r.Run(t.Context(), command("wp", "x"))

	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
	assert.Contains(t, err.Error(), `"wp-cli"`)
}

func TestRunDaemonTextInsideProgramErrorIsOutput(t *testing.T) {
	r, _ := stubDocker(t, `echo 'Error: the API said: Error response from daemon: boom' >&2
exit 1`)

	out, err := r.Run(t.Context(), command("wp", "x"))

	require.NoError(t, err)
	assert.Equal(t, 1, out.ExitCode)
}

func TestRunDaemonErrorPrefixes(t *testing.T) {
	for _, stderr := range []string{
		"docker: Error response from daemon: No such container: wp-cli",
		"failed to connect to the docker API at unix:///x.sock; check if the path is correct",
		"\n  Cannot connect to the Docker daemon at unix:///x.sock. Is the docker daemon running?",
	} {
		t.Run(stderr, func(t *testing.T) {
			r, _ := stubDocker(t, "printf '"+stderr+"' >&2\nexit 1")

			_, err := r.Run(t.Context(), command("wp", "x"))

			assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
		})
	}
}

func TestRunProgramNotFoundOnStdoutIsExit127(t *testing.T) {
	r, _ := stubDocker(t, `echo 'OCI runtime exec failed: exec failed: unable to start container process: exec: "wp": executable file not found in $PATH'
exit 127`)

	out, err := r.Run(t.Context(), command("wp", "x"))

	require.NoError(t, err)
	assert.Equal(t, 127, out.ExitCode)
}

func TestRunProgramOwnNotFoundTextKeepsItsCode(t *testing.T) {
	r, _ := stubDocker(t, `echo 'Error: executable file not found' >&2
exit 126`)

	out, err := r.Run(t.Context(), command("wp", "x"))

	require.NoError(t, err)
	assert.Equal(t, 126, out.ExitCode)
}

func TestRunEmptyArgv(t *testing.T) {
	r, argsFile := stubDocker(t, `exit 0`)

	_, err := r.Run(t.Context(), tools.Command{})

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.NoFileExists(t, argsFile)
}

func TestRunProgramNotFoundIsExit127(t *testing.T) {
	for _, code := range []string{"126", "127"} {
		t.Run(code, func(t *testing.T) {
			r, _ := stubDocker(t, `echo 'OCI runtime exec failed: exec failed: unable to start container process: exec: "wp": executable file not found in $PATH: unknown' >&2
exit `+code)

			out, err := r.Run(t.Context(), command("wp", "x"))

			require.NoError(t, err)
			assert.Equal(t, 127, out.ExitCode)
			assert.Contains(t, out.Stderr, "executable file not found")
		})
	}
}

func TestRunOtherExitCodesPass(t *testing.T) {
	r, _ := stubDocker(t, `echo 'Error: nope' >&2; exit 126`)

	out, err := r.Run(t.Context(), command("wp", "x"))

	require.NoError(t, err)
	assert.Equal(t, 126, out.ExitCode, "126 without Docker's not-found message is the program's own code")
}

func TestRunLocalDeadlineIsTimeout(t *testing.T) {
	r, _ := stubDocker(t, `exec sleep 5`)
	r.graceTime = 50 * time.Millisecond

	start := time.Now()
	_, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp", "x"}, Timeout: 50 * time.Millisecond, MaxOutput: testMaxOutput})

	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestRunOutputOverLimitFails(t *testing.T) {
	r, _ := stubDocker(t, `exec yes x`)

	_, err := r.Run(t.Context(), tools.Command{Argv: []string{"wp", "x"}, MaxOutput: 1000, Timeout: 10 * time.Second})

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "larger than the limit")
	assert.ErrorIs(t, err, domain.ErrOutputLimit)
}

func TestInvalidContainerNames(t *testing.T) {
	for _, name := range []string{"", "--privileged", "-it"} {
		t.Run("name="+name, func(t *testing.T) {
			r, argsFile := stubDocker(t, `exit 0`)
			r.container = name

			require.Error(t, r.Open(t.Context()))
			_, err := r.Run(t.Context(), command("wp", "x"))

			require.Error(t, err)
			assert.Equal(t, domain.KindFailed, domain.KindOf(err))
			assert.NoFileExists(t, argsFile, "docker must not run")
		})
	}
}

func TestCloseReturnsNil(t *testing.T) {
	assert.NoError(t, New("wp-cli", nil).Close())
}
