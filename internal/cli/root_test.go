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

// The help describes what the command does now: no investigation by a model
// yet.
func TestRootHelpPromisesOnlyWhatIsBuilt(t *testing.T) {
	code, stdout, _ := runCLI(t.Context(), "--help")

	assert.Equal(t, 0, code)
	assert.True(t, strings.HasPrefix(stdout, "Audit WordPress sites over SSH and report what needs attention\n"), stdout)
	assert.NotContains(t, stdout, "LLM")
}
