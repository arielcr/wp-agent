package sshexec

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var hostile = []string{
	"", " ", "a b", "'", "''", `"`, `\`, `\'`, `'\`, `a\`, "$(id)", "`id`", "; rm -rf /", "&& id", "| id", "> /tmp/x",
	"$HOME", "${HOME}", "~", "*", "a\nb", "\n", "-rf", "-n", "-e", "%s", "--", "é", "!!", "#x", "a\tb", "\r", "'\"'\"'", `\\`, `\n`,
}

// roundTrip runs printf through a real sh and returns what it printed.
func roundTrip(t testing.TB, arg string) string {
	t.Helper()
	line, err := quote([]string{"printf", "%s", arg})
	require.NoError(t, err)
	out, err := exec.Command("sh", "-c", line).Output() //nolint:gosec // A fixed program: the test checks what the shell does with the quoted line.
	require.NoError(t, err)
	return string(out)
}

func TestQuoteRoundTrip(t *testing.T) {
	for _, arg := range hostile {
		t.Run(arg, func(t *testing.T) {
			assert.Equal(t, arg, roundTrip(t, arg))
		})
	}
}

func TestQuoteJoinsArguments(t *testing.T) {
	line, err := quote([]string{"wp", "plugin", "it's"})

	require.NoError(t, err)
	assert.Equal(t, `'wp' 'plugin' 'it'\''s'`, line)
}

func TestQuoteRejectsNUL(t *testing.T) {
	_, err := quote([]string{"wp", "a\x00b"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "NUL")
}

func TestQuoteRejectsEmptyArgv(t *testing.T) {
	_, err := quote(nil)

	require.Error(t, err)
}

func FuzzQuoteRoundTrip(f *testing.F) {
	for _, arg := range hostile {
		f.Add(arg)
	}
	f.Fuzz(func(t *testing.T, arg string) {
		if strings.ContainsRune(arg, 0) {
			t.Skip("NUL is rejected, which another test covers")
		}
		assert.Equal(t, arg, roundTrip(t, arg))
	})
}

func TestQuoteRejectsLongCommands(t *testing.T) {
	_, err := quote([]string{"wp", strings.Repeat("a", maxCommandLen)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too long")

	line, err := quote([]string{"wp", strings.Repeat("a", maxCommandLen-10)})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(line), maxCommandLen)
}
