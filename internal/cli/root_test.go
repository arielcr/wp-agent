package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := newRootCmd(&out, io.Discard)
	cmd.SetArgs([]string{"version"})
	require.NoError(t, cmd.Execute())
	assert.Regexp(t, `^wp-agent \S+\n$`, out.String())
}

// The help opens with the project's tagline, then says what the commands do,
// and promises only what is built.
func TestRootHelp(t *testing.T) {
	code, stdout, _ := runCLI(t.Context(), "--help")

	assert.Equal(t, 0, code)
	assert.True(t, strings.HasPrefix(stdout, "An AI agent for WordPress sites, written in Go.\n\n"), stdout)
	intro, _, ok := strings.Cut(stdout, "\nUsage:")
	require.True(t, ok, stdout)
	intro = strings.Join(strings.Fields(intro), " ")
	for _, want := range []string{
		"over SSH", "WP-CLI", "Run a full audit, or ask it a question in plain English.",
		"Fixed rules find the problems and decide their severity", "read-only tools",
	} {
		assert.Contains(t, intro, want)
	}
	for _, later := range []string{"init", "JSON", "approval", "update_plugin"} {
		assert.NotContains(t, stdout, later, "not built yet")
	}
	for _, cmd := range []string{"audit", "ask", "version"} {
		assert.Regexp(t, `(?m)^  `+cmd+` +\S`, stdout, "the help lists %s", cmd)
	}
}

// The short help is what other tools show, such as a shell's completion.
func TestRootShortHelpIsTheTagline(t *testing.T) {
	assert.Equal(t, "An AI agent for WordPress sites, written in Go.", newRootCmd(io.Discard, io.Discard).Short)
}
