package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

var demo = domain.SiteRef{Name: "demo", URL: "http://localhost:8080"}

const where = "docker wp-agent-demo-cli, /var/www/html"

var update = agent.Action{
	Tool:        "update_plugin",
	Description: "Update the plugin acme-forms from 1.2.0 to 1.3.0 on demo. No backup is made.",
	Params:      json.RawMessage(`{"plugin":"acme-forms"}`),
}

// The confirmer must be what the loop takes.
var _ agent.Confirmer = (*Confirmer)(nil)

func TestOnlyYOrYesConfirms(t *testing.T) {
	tests := []struct {
		input   string
		want    bool
		wantErr string
	}{
		{"y\n", true, ""},
		{"Y\n", true, ""},
		{"yes\n", true, ""},
		{"YES\n", true, ""},
		{"Yes\r\n", true, ""},
		{"  yes \t\n", true, ""},
		{"\n", false, ""},
		{"n\n", false, ""},
		{"no\n", false, ""},
		{"ye\n", false, ""},
		{"yeah\n", false, ""},
		{"yes please\n", false, ""},
		{"y es\n", false, ""},
		{"\"y\"\n", false, ""},
		{"ok\n", false, ""},
		{"1\n", false, ""},
		{"true\n", false, ""},
		{"yeſ\n", false, ""}, // a long s, which Unicode case folding takes for an s
		{"y\u200b\n", false, ""},
		{"", false, "the input ended without an answer"},
		{"y", false, "the input ended without an answer"}, // no line break: the line was never finished
		{"yes", false, "the input ended without an answer"},
		{"y" + strings.Repeat(" ", 64) + "\n", false, ""}, // longer than 64 bytes: a no, whatever it holds
		{strings.Repeat(" ", 61) + "yes\n", true, ""},     // 64 bytes
		{strings.Repeat("y", 1<<20) + "\n", false, ""},
	}
	for _, tt := range tests {
		name := strings.ReplaceAll(tt.input, "\n", `\n`)
		if len(name) > 40 {
			name = name[:20] + fmt.Sprintf("... (%d bytes)", len(tt.input))
		}
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			c := New(strings.NewReader(tt.input), &out, demo, where)

			ok, err := c.Confirm(t.Context(), update)

			assert.Equal(t, tt.want, ok)
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tt.wantErr)
			}
			assert.Contains(t, out.String(), "Run it? Only y or yes runs it [y/N]: ")
		})
	}
}

// TestTypedAheadLineNeverAnswersTheNextQuestion: a line typed while an
// earlier change ran, or left over from the last answer, is dropped before the
// next question, so only a line typed after the question can confirm it.
func TestTypedAheadLineNeverAnswersTheNextQuestion(t *testing.T) {
	var out bytes.Buffer
	c := New(strings.NewReader("y\ny\n"), &out, demo, where)

	first, err := c.Confirm(t.Context(), update)
	require.NoError(t, err)
	second, err := c.Confirm(t.Context(), update)

	assert.True(t, first)
	assert.False(t, second, "the second y was typed before the second question")
	require.EqualError(t, err, "the input ended without an answer")
	assert.Equal(t, 2, strings.Count(out.String(), "Run it?"))
}

// TestInputThatCantBeClearedDenies: when the input is a file whose pending
// input can't be flushed, such as a pipe, a stale line could answer, so the
// call is denied with the reason and nothing is read.
func TestInputThatCantBeClearedDenies(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	_, err = io.WriteString(w, "yes\n")
	require.NoError(t, err)
	var out bytes.Buffer

	ok, err := New(r, &out, demo, where).Confirm(t.Context(), update)

	assert.False(t, ok)
	require.ErrorContains(t, err, "can't clear what was typed before the question")
	assert.NotContains(t, out.String(), "Run it?", "no question that can't be answered safely")
}

// failingReader fails every read.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("input/output error") }

func TestReadErrorDenies(t *testing.T) {
	var out bytes.Buffer

	ok, err := New(failingReader{}, &out, demo, where).Confirm(t.Context(), update)

	assert.False(t, ok)
	require.EqualError(t, err, "can't read the answer: input/output error")
	assert.True(t, strings.HasSuffix(out.String(), ": \n"), "the prompt's line is ended: %q", out.String())
}

func TestNothingIsAskedOnceTheContextHasEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer

	ok, err := New(strings.NewReader("yes\n"), &out, demo, where).Confirm(ctx, update)

	assert.False(t, ok)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, out.String(), "no prompt after Ctrl-C")
}

// TestCancelWhileWaiting checks that Confirm returns when ctx ends, although
// the read can't be stopped, and that the read it leaves behind never answers
// a later question.
func TestCancelWhileWaiting(t *testing.T) {
	in, typing := io.Pipe()
	t.Cleanup(func() { _ = typing.Close() })
	var out bytes.Buffer
	c := New(in, &out, demo, where)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	ok, err := c.Confirm(ctx, update)

	assert.False(t, ok)
	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), 5*time.Second, "Confirm returns when ctx ends, even while a read is blocked")
	assert.True(t, strings.HasSuffix(out.String(), ": \n"), "the prompt's line is ended")

	// The read left behind takes the next line, but it answers nothing.
	written := make(chan struct{})
	go func() {
		_, _ = io.WriteString(typing, "yes\n")
		close(written)
	}()
	<-written
	before := out.String()
	ok, err = c.Confirm(t.Context(), update)
	assert.False(t, ok, "a line typed for an earlier question must never confirm a later one")
	require.EqualError(t, err, "an earlier question was left without an answer, so nothing more is asked")
	assert.Equal(t, before, out.String(), "no prompt")
}

func TestPrompt(t *testing.T) {
	var out bytes.Buffer
	c := New(strings.NewReader("n\n"), &out, domain.SiteRef{Name: "staging", URL: "https://staging.example.com"}, "ssh deploy@example.com, /var/www/html")

	_, err := c.Confirm(t.Context(), agent.Action{
		Tool:        "update_plugin",
		Description: "Update the plugin acme-forms from 1.2.0 to 1.3.0.\nNo backup is made.",
		Params:      json.RawMessage(`{"plugin":"acme-forms","force":false,"versions":[1,2]}`),
	})

	require.NoError(t, err)
	assert.Equal(t, `
wp-agent asks before a tool changes the site. This call hasn't run yet.
  Site        staging (ssh deploy@example.com, /var/www/html, https://staging.example.com)
  Tool        update_plugin
  Action      Update the plugin acme-forms from 1.2.0 to 1.3.0. No backup is made.
  Parameters  force: false
              plugin: acme-forms
              versions: [1,2]
Run it? Only y or yes runs it [y/N]: `, out.String())
}

func TestPromptParameters(t *testing.T) {
	tests := []struct {
		name, params, want string
	}{
		{"none", `{}`, "  Parameters  none\n"},
		{"empty", ``, "  Parameters  none\n"},
		{"not an object", `["acme"]`, `  Parameters  ["acme"]` + "\n"},
		{"not JSON", `plugin=acme`, "  Parameters  plugin=acme\n"},
		{"null", `null`, "  Parameters  null\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			a := update
			a.Params = json.RawMessage(tt.params)

			_, _ = New(strings.NewReader("\n"), &out, demo, where).Confirm(t.Context(), a)

			assert.Contains(t, out.String(), tt.want)
		})
	}
}

// TestPromptCapsTheDescriptionAsTheReportDoes: the question shows the
// description up to the cap that the report keeps, so the report never shows
// more than the user saw.
func TestPromptCapsTheDescriptionAsTheReportDoes(t *testing.T) {
	whole := strings.Repeat("acme ", domain.MaxActionText/5-1) + "acme!"
	require.Len(t, []rune(whole), domain.MaxActionText)
	for _, tt := range []struct {
		name, description string
		whole             bool
	}{{"at the cap", whole, true}, {"over it", whole + "?", false}} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			c := New(strings.NewReader("n\n"), &out, domain.SiteRef{Name: "demo", URL: "http://localhost:8080"}, "docker demo")

			_, err := c.Confirm(t.Context(), agent.Action{Tool: "update_plugin", Description: tt.description, Params: json.RawMessage(`{}`)})

			require.NoError(t, err)
			if tt.whole {
				assert.Contains(t, out.String(), "  Action      "+whole+"\n")
				return
			}
			assert.NotContains(t, out.String(), whole)
			assert.Contains(t, out.String(), "…\n  Parameters")
		})
	}
}

// TestPromptIsClean: every value comes from the model or the site, so none can
// move the cursor, clear the screen, hide text, show a secret or push the
// question off the screen.
func TestPromptIsClean(t *testing.T) {
	const secret = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789" //nolint:gosec // Made up.
	hostile := "acme\x1b[2J\x1b[1;1H\x1b]0;title\x07\r\b\u202egnp.exe\u200b token=" + secret
	params := map[string]string{"plugin": hostile, "long": strings.Repeat("x", 5000), hostile: "key"}
	for i := range 20 {
		params["p"+string(rune('a'+i))] = "v"
	}
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	var out bytes.Buffer
	c := New(strings.NewReader("n\n"), &out, domain.SiteRef{Name: "demo\x1b[31m", URL: "http://localhost:8080/\x1b[0m"}, "docker \x1b[1macme\r")

	_, err = c.Confirm(t.Context(), agent.Action{Tool: "update_plugin\x1b[8m", Description: hostile + strings.Repeat(" more", 2000), Params: raw})

	require.NoError(t, err)
	prompt := out.String()
	t.Logf("prompt:\n%s", prompt)
	for _, r := range prompt {
		if r != '\n' {
			assert.False(t, unicode.IsControl(r) || unicode.Is(unicode.Cf, r), "character %U in the prompt", r)
		}
	}
	assert.NotContains(t, prompt, secret)
	assert.Contains(t, prompt, "token=[redacted]")
	assert.Contains(t, prompt, "  Site        demo (docker acme, http://localhost:8080/)\n")
	assert.Contains(t, prompt, ": key\n", "a name and its value are cleaned apart")
	lines := strings.Split(prompt, "\n")
	assert.LessOrEqual(t, len(lines), 20, "a long list of parameters is cut")
	for _, l := range lines {
		limit := 2 + 12 + maxName + len(": ") + maxValue // a parameter
		if strings.HasPrefix(l, "  Action  ") {
			limit = 2 + 12 + domain.MaxActionText
		}
		assert.LessOrEqual(t, len([]rune(l)), limit, "every value is capped: %q", l)
	}
	assert.Contains(t, prompt, "more not shown")
	assert.True(t, strings.HasSuffix(prompt, "Run it? Only y or yes runs it [y/N]: "), "the question stays last")
}
