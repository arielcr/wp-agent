//go:build linux || darwin

package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

// questions is the standard error of a Confirmer: it says on asked when a
// question has been written.
type questions struct {
	buf   bytes.Buffer
	asked chan struct{}
}

func (q *questions) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("[y/N]: ")) {
		q.asked <- struct{}{}
	}
	return q.buf.Write(p)
}

// waitForLine waits until a whole line can be read from the terminal f,
// which then holds what was typed on the other side.
func waitForLine(t *testing.T, f *os.File) {
	t.Helper()
	fds := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLIN}} //nolint:gosec // A file descriptor fits an int32.
	n, err := unix.Poll(fds, 5000)
	require.NoError(t, err)
	require.Equal(t, 1, n, "nothing arrived on the terminal")
}

// TestTypedAheadYesNeverAnswersOnARealTerminal opens a real pseudo-terminal
// pair and gives the Confirmer its terminal side as standard input, as the CLI
// does. A "y" typed after the first question was answered, as while the
// change ran, waits on the terminal. The next question drops it first, with
// the system's own flush, so it never answers that question, which waits for
// a line typed after it. CI runs this on Linux, and macOS runs the BSD flush.
func TestTypedAheadYesNeverAnswersOnARealTerminal(t *testing.T) {
	user, stdin := openPTY(t)
	stderr := &questions{asked: make(chan struct{}, 2)}
	c := New(stdin, stderr, domain.SiteRef{Name: "demo", URL: "http://localhost:8080"}, "docker demo")
	action := agent.Action{Tool: "update_plugin", Description: "Update acme.", Params: json.RawMessage(`{"plugin":"acme"}`)}

	go func() {
		<-stderr.asked
		_, _ = user.Write([]byte("n\n"))
	}()
	ok, err := c.Confirm(t.Context(), action)
	require.NoError(t, err)
	require.False(t, ok, "the first question took the answer typed after it")

	_, err = user.Write([]byte("y\n"))
	require.NoError(t, err)
	waitForLine(t, stdin)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()

	ok, err = c.Confirm(ctx, action)

	assert.False(t, ok, "the typed-ahead yes answered the second question")
	require.ErrorIs(t, err, context.DeadlineExceeded, "the question waited for a line typed after it")
	assert.Equal(t, 2, bytes.Count(stderr.buf.Bytes(), []byte("[y/N]: ")), "both questions were asked")
}
