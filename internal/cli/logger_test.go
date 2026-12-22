package cli

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestVerboseLogIsSanitized(t *testing.T) {
	var buf bytes.Buffer
	log := newLogger(&buf, true).With("site", "jane@example.com")

	log.Debug("tool call password=hunter2-secret",
		"params", `{"prefix":"password=hunter2-secret"}`,
		"error", errors.New("\x1b[31mtoken=hunter2-secret-token"),
		slog.Group("call", "text", "bob@example.com"),
		"bytes", 12)

	got := buf.String()
	for _, leak := range []string{"hunter2", "jane@example.com", "bob@example.com", "\x1b", `\x1b`} {
		assert.NotContains(t, got, leak)
	}
	assert.Contains(t, got, "site=[email]")
	assert.Contains(t, got, "call.text=[email]")
	assert.Contains(t, got, "bytes=12", "other kinds stay as they are")
	assert.Contains(t, got, "level=DEBUG")
}

func TestVerboseLogKeepsTheHostOfALostConnection(t *testing.T) {
	var buf bytes.Buffer
	lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: `The SSH connection to "deploy@example.com" was lost. password=hunter2-secret`}

	newLogger(&buf, true).Debug("tool call", "error", lost, "other", errors.New("deploy@example.com"))

	assert.Contains(t, buf.String(), `deploy@example.com\" was lost. password=[redacted]`)
	assert.Contains(t, buf.String(), "other=[email]")
}

func TestQuietLogWritesNothing(t *testing.T) {
	var buf bytes.Buffer

	newLogger(&buf, false).Debug("password=hunter2-secret")

	assert.Empty(t, buf.String())
}
