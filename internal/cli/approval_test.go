package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

// changingTool is a fake tool that can change the site, with the optional
// Describe method. It records its calls and changes nothing.
type changingTool struct{ calls []string }

func (*changingTool) Name() string        { return "update_plugin" }
func (*changingTool) Description() string { return "Updates one plugin. This tool changes the site." }

func (*changingTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"plugin":{"type":"string"}},"required":["plugin"],"additionalProperties":false}`)
}
func (*changingTool) Permission() domain.Permission { return domain.PermissionMutating }

func (*changingTool) Describe(_ context.Context, params json.RawMessage) (string, error) {
	var p struct{ Plugin string }
	if err := json.Unmarshal(params, &p); err != nil {
		return "", err
	}
	return "Update the plugin " + p.Plugin + " from 1.2.0 to 1.3.0. No backup is made.", nil
}

func (c *changingTool) Execute(_ context.Context, params json.RawMessage) (agent.Result, error) {
	c.calls = append(c.calls, string(params))
	return agent.Result{Content: "Updated.", Summary: "1.3.0 is installed"}, nil
}

// lineReader gives one line per read, as a terminal in canonical mode does, so
// each answer is read only after its question.
type lineReader struct{ lines []string }

func (r *lineReader) Read(p []byte) (int, error) {
	if len(r.lines) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.lines[0])
	r.lines[0] = r.lines[0][n:]
	if r.lines[0] == "" {
		r.lines = r.lines[1:]
	}
	return n, nil
}

// typed is a reader that gives these answers, one line per question.
func typed(answers ...string) io.Reader {
	r := &lineReader{}
	for _, a := range answers {
		r.lines = append(r.lines, a+"\n")
	}
	return r
}

// askRun is one ask through runAsk, with the stub site, a fake mutating tool
// and the given standard input.
type askRun struct {
	err            error
	stdout, stderr string
}

// onTerminals says which of standard input and standard error the run takes
// for terminals.
type onTerminals struct{ stdin, stderr bool }

var (
	bothTerminals = onTerminals{stdin: true, stderr: true}
	noTerminal    = onTerminals{}
)

func askChanging(t *testing.T, s *stubSite, tool *changingTool, approval domain.Approval, terms onTerminals, stdin io.Reader) askRun {
	t.Helper()
	deps := askDeps{
		wire:           wire,
		mutating:       func(*tools.Set) []agent.Tool { return []agent.Tool{tool} },
		stdin:          stdin,
		interactive:    terms.stdin,
		stderrTerminal: terms.stderr,
	}
	opts := askOptions{config: s.config, approval: approvalFlag(approval), failOn: failOnFlag(domain.SeverityCritical)}
	var stdout, stderr bytes.Buffer
	err := runAsk(t.Context(), opts, "Update acme-forms and hello.", deps, &stdout, &stderr)
	t.Logf("stderr:\n%s\nstdout:\n%s", stderr.String(), stdout.String())
	return askRun{err: err, stdout: stdout.String(), stderr: stderr.String()}
}

// twoUpdates is a model that asks for two updates, then answers.
func twoUpdates(t *testing.T) *fakeClaude {
	t.Helper()
	return newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"acme-forms"}`),
		toolUse(2, "update_plugin", `{"plugin":"hello"}`),
		toolUse(3, "submit_report", `{"summary":"Done."}`),
	)
}

// offered returns the names of the tools of the first request to the model.
func offered(api *fakeClaude) []string {
	var names []string
	for _, tool := range api.request(0).Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestAskConfirmAsksBeforeEachChange(t *testing.T) {
	s := newStubSite(t)
	api := twoUpdates(t)
	tool := &changingTool{}

	r := askChanging(t, s, tool, domain.ApprovalConfirm, bothTerminals, typed("y", "no"))

	require.NoError(t, r.err)
	s.requireClosed()
	assert.Equal(t, []string{`{"plugin":"acme-forms"}`}, tool.calls, "only the confirmed call ran")
	assert.Contains(t, offered(api), "update_plugin")
	assert.Contains(t, api.request(0).System[0].Text, "this run offers tools that change the site")
	assert.Contains(t, api.request(0).System[0].Text, "The user approves each call before it runs.")

	assert.Equal(t, 2, strings.Count(r.stderr, "Run it? Only y or yes runs it [y/N]: "), "one question per call")
	assert.Regexp(t, `\n  Site        acme \(ssh example-host, /var/www/html, http://127\.0\.0\.1:\d+\)\n`, r.stderr)
	assert.Contains(t, r.stderr, "\n  Tool        update_plugin\n")
	assert.Contains(t, r.stderr, "\n  Action      Update the plugin acme-forms from 1.2.0 to 1.3.0. No backup is made.\n")
	assert.Contains(t, r.stderr, "\n  Parameters  plugin: hello\n")
	assert.NotContains(t, r.stdout, "Run it?", "standard output holds only the report")
	assert.NotContains(t, r.stderr, "non-interactive")

	assert.Contains(t, r.stdout, "\nChanges\n"+
		`  PERFORMED  update_plugin {"plugin":"acme-forms"}`+"\n"+
		"             Update the plugin acme-forms from 1.2.0 to 1.3.0. No backup is made.\n"+
		"             Result: 1.3.0 is installed\n"+
		`  DENIED     update_plugin {"plugin":"hello"}`+"\n"+
		"             Update the plugin hello from 1.2.0 to 1.3.0. No backup is made.\n"+
		"             Reason: the user declined it\n"+
		"  The findings below come from what each tool read the first time it ran, which may be before these\n"+
		"  changes.\n\nFindings from the rules\n")
}

func TestAskConfirmWithoutATerminalDeniesEveryChange(t *testing.T) {
	s := newStubSite(t)
	twoUpdates(t)
	tool := &changingTool{}

	r := askChanging(t, s, tool, domain.ApprovalConfirm, noTerminal, typed("y", "y"))

	require.NoError(t, r.err)
	assert.Empty(t, tool.calls)
	assert.True(t, strings.HasPrefix(r.stderr, nonInteractiveNotice+"\n"), "said once, at the start")
	assert.Equal(t, 1, strings.Count(r.stderr, nonInteractiveNotice))
	assert.NotContains(t, r.stderr, "Run it?", "nothing is asked")
	assert.Contains(t, r.stdout, "\nChanges\n  No changes were made.\n"+
		`  DENIED     update_plugin {"plugin":"acme-forms"}`+"\n"+
		"             Update the plugin acme-forms from 1.2.0 to 1.3.0. No backup is made.\n"+
		"             Reason: cannot ask for approval in a non-interactive run\n")
}

// TestAskConfirmNeedsTheQuestionToBeSeen: with standard error redirected, the
// user would answer a question they can't read, so nothing is asked.
func TestAskConfirmNeedsTheQuestionToBeSeen(t *testing.T) {
	s := newStubSite(t)
	twoUpdates(t)
	tool := &changingTool{}

	r := askChanging(t, s, tool, domain.ApprovalConfirm, onTerminals{stdin: true}, typed("y", "y"))

	require.NoError(t, r.err)
	assert.Empty(t, tool.calls)
	assert.True(t, strings.HasPrefix(r.stderr, hiddenQuestionNotice+"\n"), "said once, at the start")
	assert.Equal(t, 1, strings.Count(r.stderr, hiddenQuestionNotice))
	assert.NotContains(t, r.stderr, "Run it?")
	assert.Contains(t, r.stdout, "             Reason: can't show the question: standard error isn't a terminal\n")
	assert.Equal(t, "Every change the model asks for will be denied: can't show the question: standard error isn't a terminal.", hiddenQuestionNotice)
}

func TestAskAutoChangesWithoutAsking(t *testing.T) {
	s := newStubSite(t)
	api := twoUpdates(t)
	tool := &changingTool{}

	r := askChanging(t, s, tool, domain.ApprovalAuto, noTerminal, typed())

	require.NoError(t, r.err)
	assert.Len(t, tool.calls, 2)
	assert.Contains(t, api.request(0).System[0].Text, "For this run, the user allowed them to run without asking: nobody confirms a call.")
	assert.NotContains(t, r.stderr, "Run it?")
	assert.NotContains(t, r.stderr, nonInteractiveNotice, "auto asks nothing, so it needs no terminal")
	assert.True(t, strings.HasPrefix(r.stderr, autoNotice+"\n"), "said once, at the start")
	assert.Equal(t, 1, strings.Count(r.stderr, autoNotice))
	assert.Equal(t, 2, strings.Count(r.stdout, "  PERFORMED  update_plugin"))
}

func TestAskReadOnlyOffersNoChange(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"I can't update anything."}`))
	tool := &changingTool{}

	r := askChanging(t, s, tool, domain.ApprovalReadOnly, bothTerminals, typed("y"))

	require.NoError(t, r.err)
	assert.NotContains(t, offered(api), "update_plugin")
	assert.Contains(t, api.request(0).System[0].Text, "Every tool is read-only")
	assert.NotContains(t, r.stdout, "Changes")
	assert.Empty(t, tool.calls)
}

// TestAskConfirmJSON: the report records every call in actions, and the
// prompt stays on standard error, so standard output is one JSON document.
func TestAskConfirmJSON(t *testing.T) {
	s := newStubSite(t)
	twoUpdates(t)
	tool := &changingTool{}
	deps := askDeps{
		wire: wire, mutating: func(*tools.Set) []agent.Tool { return []agent.Tool{tool} },
		stdin: typed("yes", ""), interactive: true, stderrTerminal: true,
	}
	opts := askOptions{config: s.config, approval: approvalFlag(domain.ApprovalConfirm), output: outputJSON}
	var stdout, stderr bytes.Buffer

	require.NoError(t, runAsk(t.Context(), opts, "Update them.", deps, &stdout, &stderr))

	doc := parseJSONOnly(t, stdout.String())
	actions, ok := doc["actions"].([]any)
	require.True(t, ok, stdout.String())
	require.Len(t, actions, 2)
	assert.Equal(t, map[string]any{
		"tool": "update_plugin", "description": "Update the plugin acme-forms from 1.2.0 to 1.3.0. No backup is made.",
		"params": `{"plugin":"acme-forms"}`, "outcome": "performed", "reason": "", "summary": "1.3.0 is installed",
	}, actions[0])
	assert.Equal(t, "denied", actions[1].(map[string]any)["outcome"], "an empty answer is a no")
	assert.Equal(t, "the user declined it", actions[1].(map[string]any)["reason"])
	assert.Equal(t, 2, strings.Count(stderr.String(), "Run it?"))
}

func TestApprovalFlag(t *testing.T) {
	s := newStubSite(t)
	for _, cmd := range [][]string{{"ask"}, {"audit", "--no-llm"}} {
		t.Run(cmd[0], func(t *testing.T) {
			code, stdout, stderr := runCLI(t.Context(), append(cmd, "--config", s.config, "--approval", "everything", "q")...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, `invalid argument "everything" for "--approval" flag: want read-only, confirm or auto`)
		})
	}
	assert.Empty(t, s.calls(), "nothing connects")

	t.Run("the values", func(t *testing.T) {
		for _, v := range []string{"read-only", "confirm", "auto"} {
			var f approvalFlag
			require.NoError(t, f.Set(v))
			assert.Equal(t, v, f.String())
		}
		var f approvalFlag
		assert.Equal(t, "read-only", f.String(), "the default")
		for _, v := range []string{"", "Auto", "readonly", "read_only", "yes", "true"} {
			assert.Error(t, f.Set(v), v)
		}
	})
}

func TestAuditSaysItNeverOffersChanges(t *testing.T) {
	s := newStubSite(t)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{"--approval", "read-only"}, ""},
		{[]string{"--approval", "confirm"}, "--approval confirm changes nothing in audit: audit never offers a tool that changes the site. Use ask for a change."},
		{[]string{"--approval", "auto"}, "--approval auto changes nothing in audit: audit never offers a tool that changes the site. Use ask for a change."},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, _, stderr := runCLI(t.Context(), append([]string{"audit", "--no-llm", "--config", s.config}, tt.args...)...)

			assert.Equal(t, 1, code, stderr)
			if tt.want == "" {
				assert.NotContains(t, stderr, "--approval")
				return
			}
			assert.True(t, strings.HasPrefix(stderr, tt.want+"\n"), stderr)
			assert.Equal(t, 1, strings.Count(stderr, "never offers"), "said once")
		})
	}
}

func TestAskConfirmNonInteractiveNotice(t *testing.T) {
	s := newStubSite(t)
	for _, args := range [][]string{
		{"ask", "--non-interactive", "--approval", "confirm"},
		{"--non-interactive", "ask", "--approval=confirm"},
		{"ask", "--approval", "confirm"}, // go test's standard input is /dev/null
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Fine."}`))

			code, _, stderr := runCLI(t.Context(), append(args, "--config", s.config, "q")...)

			assert.Equal(t, 0, code, stderr)
			assert.True(t, strings.HasPrefix(stderr, nonInteractiveNotice+"\n"), stderr)
			assert.Equal(t, 1, strings.Count(stderr, nonInteractiveNotice))
		})
	}
}

func TestApprovalHelp(t *testing.T) {
	_, ask, _ := runCLI(t.Context(), "ask", "--help")
	assert.Regexp(t, `--approval mode +what the model may do with tools that change the site: read-only`, ask)
	assert.Contains(t, ask, "Only this flag sets it")
	assert.Contains(t, ask, "(default read-only)")
	assert.Regexp(t, `--timeout duration +time limit, counted from when the connection is open, including the time you take to answer a\s+confirmation`, ask)

	_, audit, _ := runCLI(t.Context(), "audit", "--help")
	assert.Regexp(t, `--approval mode +accepted so a command line can be shared with ask, and ignored: audit never offers a tool\s+that changes the site`, audit)
}

func TestApprovalIsAConfigErrorOutsideTheFlag(t *testing.T) {
	s := newStubSite(t)
	t.Run("WP_AGENT_APPROVAL", func(t *testing.T) {
		t.Setenv("WP_AGENT_APPROVAL", "auto")

		code, stdout, _ := runCLI(t.Context(), "audit", "--no-llm", "--config", s.config, "--output", "json")

		doc := requireErrorDoc(t, stdout, kindConfig, 2)
		assert.Equal(t, 2, code)
		assert.Contains(t, doc["error"].(map[string]any)["message"], "WP_AGENT_APPROVAL is set, but only the --approval flag sets the approval mode")
	})
	t.Run("approval in the file", func(t *testing.T) {
		config, err := os.ReadFile(s.config)
		require.NoError(t, err)
		path := s.write("approval.yaml", "approval: auto\n"+string(config))

		code, _, stderr := runCLI(t.Context(), "ask", "--config", path, "--approval", "read-only", "q")

		assert.Equal(t, 2, code)
		assert.Contains(t, stderr, path+":1: approval is not a config key: only the --approval flag sets the approval mode")
	})
	assert.Empty(t, s.calls(), "nothing connects")
}

// The confirmer of a run that can't ask says why.
func TestRefuserDenies(t *testing.T) {
	ok, err := refuser{errNonInteractive}.Confirm(t.Context(), agent.Action{})
	assert.False(t, ok)
	assert.True(t, errors.Is(err, errNonInteractive))
	assert.EqualError(t, err, "cannot ask for approval in a non-interactive run")
}

func TestConfirmerNeedsBothTerminals(t *testing.T) {
	site := domain.SiteRef{Name: "acme"}
	for _, tt := range []struct {
		terms onTerminals
		want  error
	}{
		{noTerminal, errNonInteractive},
		{onTerminals{stderr: true}, errNonInteractive},
		{onTerminals{stdin: true}, errQuestionHidden},
	} {
		c := confirmer(tt.terms.stdin, tt.terms.stderr, strings.NewReader("y\n"), &bytes.Buffer{}, site, "ssh acme, /srv")
		ok, err := c.Confirm(t.Context(), agent.Action{Tool: "update_plugin", Description: "x"})
		assert.False(t, ok)
		assert.ErrorIs(t, err, tt.want)
	}
	var out bytes.Buffer
	ok, err := confirmer(true, true, strings.NewReader("y\n"), &out, site, "ssh acme, /srv").
		Confirm(t.Context(), agent.Action{Tool: "update_plugin", Description: "x"})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Contains(t, out.String(), "Run it?")
}

// TestIsTerminal: only a terminal counts. Character devices such as /dev/zero
// or /dev/urandom are not terminals, nor is /dev/null.
func TestIsTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the devices are Unix ones")
	}
	pipe, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pipe.Close(); _ = w.Close() })
	file, err := os.Create(filepath.Join(t.TempDir(), "answers"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	for _, name := range []string{"/dev/null", "/dev/zero", "/dev/urandom", "/dev/random"} {
		f, err := os.Open(name) //nolint:gosec // A fixed device name.
		require.NoError(t, err)
		t.Cleanup(func() { _ = f.Close() })
		assert.False(t, isTerminal(f), name)
		assert.False(t, fileIsTerminal(f), name)
	}
	assert.False(t, isTerminal(pipe))
	assert.False(t, fileIsTerminal(w))
	assert.False(t, isTerminal(file))
	assert.False(t, fileIsTerminal(&bytes.Buffer{}))
	assert.False(t, isTerminal(strings.NewReader("y\n")))
}
