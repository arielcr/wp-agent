package cli

import (
	"bytes"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// TestMain lets a test run this binary as if it were wp-agent, to test what
// only a process has: signals and a closed standard output. That process gets
// the environment its test chose. The tests themselves run without the
// machine's Claude credentials, so none can find a key or a profile and bill
// its owner. Nor do they get the WP_AGENT_ settings of the developer's shell,
// which would change what they run.
func TestMain(m *testing.M) {
	if os.Getenv("WP_AGENT_TEST_EXECUTE") == "1" {
		os.Exit(Execute())
	}
	for _, name := range []string{"WP_AGENT_MODEL", "WP_AGENT_EFFORT", "WP_AGENT_SITE", "WP_AGENT_MAX_ITERATIONS", "WP_AGENT_TIMEOUT"} {
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
	os.Exit(testenv.IsolateAnthropicMain(m))
}

// command returns wp-agent as a process of its own, with an audit to run.
func (s *stubSite) command(extra ...string) *exec.Cmd {
	s.t.Helper()
	cmd := exec.CommandContext(s.t.Context(), os.Args[0], append([]string{"audit", "--no-llm", "--config", s.config}, extra...)...) //nolint:gosec // This test binary.
	cmd.Env = append(os.Environ(), "WP_AGENT_TEST_EXECUTE=1")
	return cmd
}

func TestSignalStillPrintsTheReport(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			s := newStubSite(t)
			s.write("hang", "")
			cmd := s.command()
			var out bytes.Buffer
			cmd.Stdout = &out
			require.NoError(t, cmd.Start())
			s.waitFor("hanging")

			require.NoError(t, cmd.Process.Signal(sig))
			_ = cmd.Wait()

			assert.Equal(t, 3, cmd.ProcessState.ExitCode())
			assert.Contains(t, out.String(), "the audit was interrupted")
			s.requireClosed()
		})
	}
}

func TestSecondSignalEndsTheProgram(t *testing.T) {
	s := newStubSite(t)
	s.write("hang", "")
	s.write("slow-close", "")
	cmd := s.command()
	require.NoError(t, cmd.Start())
	s.waitFor("hanging")
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	require.Eventually(t, func() bool { return s.calls() == "open close" }, 10*time.Second, 10*time.Millisecond)

	start := time.Now()
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	_ = cmd.Wait()

	assert.Less(t, time.Since(start), 2*time.Second, "it waited for the connection to close")
	assert.Equal(t, -1, cmd.ProcessState.ExitCode(), "ended by the signal")
}

// TestClosedOutputStillCloses is "wp-agent audit | head -1": writing to the
// closed pipe must not end the program before the connection is closed.
func TestClosedOutputStillCloses(t *testing.T) {
	s := newStubSite(t)
	cmd := s.command()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	var errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = w, &errOut
	require.NoError(t, cmd.Start())
	require.NoError(t, w.Close())
	require.NoError(t, r.Close())

	_ = cmd.Wait()

	assert.Equal(t, 3, cmd.ProcessState.ExitCode(), errOut.String())
	s.requireClosed()
}
