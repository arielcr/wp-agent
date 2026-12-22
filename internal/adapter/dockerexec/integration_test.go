//go:build integration

package dockerexec_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/adapter/dockerexec"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/testenv"
	"github.com/arielcr/wp-agent/internal/tools"
)

const demoContainer = "wp-agent-demo-cli"

// testMaxOutput is the output limit of the tests' commands. The tools package
// always sets one, so the runners have no default.
const testMaxOutput = 1 << 20

// command returns a command with the limits the tools package would set.
func command(argv ...string) tools.Command {
	return tools.Command{Argv: argv, Timeout: 30 * time.Second, MaxOutput: testMaxOutput}
}

// openDemo returns a Runner for the demo container, or skips the test when the
// demo isn't running.
func openDemo(t *testing.T) *dockerexec.Runner {
	t.Helper()
	r := dockerexec.New(demoContainer, nil)
	if err := r.Open(t.Context()); err != nil {
		testenv.Unavailable(t, "the demo container is not running (%v): run `make demo-up`", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestIntegrationPluginList(t *testing.T) {
	r := openDemo(t)

	// Read only, as the end-to-end test that runs at the same time requires.
	// In its default context, WP-CLI 3.0 logs in an administrator for plugin
	// commands, and the update check refreshes update data.
	out, err := r.Run(t.Context(), command("wp", "--context=cli", "--skip-plugins", "--skip-themes",
		"plugin", "list", "--skip-update-check", "--format=json"))

	require.NoError(t, err)
	require.Zero(t, out.ExitCode, out.Stderr)
	var plugins []struct{ Name string }
	require.NoError(t, json.Unmarshal([]byte(out.Stdout), &plugins))
	assert.NotEmpty(t, plugins)
}

func TestIntegrationArgumentArrivesUnchanged(t *testing.T) {
	r := openDemo(t)
	arg := `two  spaces "double" 'single' $(id) ; | * ` + "`id`"

	out, err := r.Run(t.Context(), command("printf", "%s", arg))

	require.NoError(t, err)
	assert.Equal(t, arg, out.Stdout)
}

func TestIntegrationTimeoutStopsTheCommand(t *testing.T) {
	r := openDemo(t)

	start := time.Now()
	out, err := r.Run(t.Context(), tools.Command{Argv: []string{"sleep", "37"}, Timeout: time.Second, MaxOutput: testMaxOutput})

	require.NoError(t, err)
	assert.Contains(t, []int{124, 143}, out.ExitCode)
	assert.Less(t, time.Since(start), 5*time.Second)

	ps, err := exec.CommandContext(t.Context(), "docker", "exec", demoContainer, "ps").Output() //nolint:gosec // Fixed program and container.
	require.NoError(t, err)
	assert.NotContains(t, string(ps), "sleep 37", "the command is still running in the container")
}

func TestIntegrationUnknownContainer(t *testing.T) {
	r := dockerexec.New("wp-agent-no-such-container", nil)

	err := r.Open(t.Context())

	require.Error(t, err)
	if strings.Contains(err.Error(), "PATH") {
		testenv.Unavailable(t, "docker is not installed")
	}
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
}

func TestIntegrationMissingProgram(t *testing.T) {
	// Before Open there is no remote timeout, after it there is: both must
	// report exit code 127.
	opened := openDemo(t)
	unopened := dockerexec.New(demoContainer, nil)

	for name, r := range map[string]*dockerexec.Runner{"before open": unopened, "after open": opened} {
		t.Run(name, func(t *testing.T) {
			out, err := r.Run(t.Context(), command("wp-agent-no-such-program"))

			require.NoError(t, err)
			assert.Equal(t, 127, out.ExitCode)
		})
	}
}
