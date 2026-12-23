package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

// askUpdates is an ask of the stub site with the real update_plugin, Task 27's
// terminal confirmer and these answers on standard input.
func askUpdates(t *testing.T, s *stubSite, stdin ...string) askRun {
	t.Helper()
	deps := askDeps{
		wire: wire, mutating: (*tools.Set).Mutating, stdin: typed(stdin...),
		interactive: true, stderrTerminal: true,
	}
	opts := askOptions{config: s.config, approval: approvalFlag(domain.ApprovalConfirm), failOn: failOnFlag(domain.SeverityCritical)}
	var stdout, stderr bytes.Buffer
	err := runAsk(t.Context(), opts, "Update akismet and hello.", deps, &stdout, &stderr)
	t.Logf("stderr:\n%s\nstdout:\n%s", stderr.String(), stdout.String())
	return askRun{err: err, stdout: stdout.String(), stderr: stderr.String()}
}

// akismetAction is what the prompt and the report say that the update of the
// demo's akismet would do.
const akismetAction = "Update the plugin akismet from 5.0 to 5.7.2. No backup is made. " +
	"To go back, run this on the server, in the site's directory or with --path=/var/www/html: " +
	"wp plugin install akismet --version=5.0 --force. " +
	"For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name."

// TestAskConfirmUpdatesAPlugin runs update_plugin through the whole ask:
// the recorder's wrapper, the loop's approval and the terminal's question,
// against the stub site, which answers with output captured from the demo.
// The question names the site, the plugin and both versions, and says that no
// backup is made. A plugin without an update is refused before any question.
func TestAskConfirmUpdatesAPlugin(t *testing.T) {
	s := newStubSite(t)
	api := newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(2, "update_plugin", `{"plugin":"hello"}`),
		toolUse(3, "submit_report", `{"summary":"akismet is updated, and hello has no update."}`),
	)

	r := askUpdates(t, s, "y")

	require.NoError(t, r.err)
	s.requireClosed()
	assert.Contains(t, offered(api), "update_plugin")
	assert.Equal(t, 1, strings.Count(r.stderr, "Run it? Only y or yes runs it [y/N]: "), "hello is refused without a question")
	assert.Regexp(t, `\nwp-agent asks before a tool changes the site\. This call hasn't run yet\.\n`+
		`  Site        acme \(ssh example-host, /var/www/html, http://127\.0\.0\.1:\d+\)\n`+
		`  Tool        update_plugin\n`, r.stderr)
	assert.Contains(t, r.stderr, "\n  Action      "+akismetAction+"\n  Parameters  plugin: akismet\nRun it?")
	assert.Equal(t, 1, strings.Count(s.wpCalls(), "plugin update"), "only the confirmed update ran")
	assert.Contains(t, s.wpCalls(), "--context=cli plugin update akismet --format=json\n")

	result := string(api.request(1).Messages[2].Content[0])
	assert.Contains(t, result, "Updated akismet from 5.0 to 5.7.2.")
	assert.Contains(t, result, "Home page: 200, as before the update.")
	refused := string(api.request(2).Messages[4].Content[0])
	assert.Contains(t, refused, "invalid_params")
	assert.Contains(t, refused, "hello 1.7.2 has no update to install")

	assert.Contains(t, r.stdout, "\nChanges\n"+
		`  PERFORMED  update_plugin {"plugin":"akismet"}`+"\n"+
		"             Update the plugin akismet from 5.0 to 5.7.2.\n"+
		"             No backup is made. To go back, run this on the server, in the site's directory or with\n"+
		"             --path=/var/www/html: wp plugin install akismet --version=5.0 --force. For a plugin\n"+
		"             that doesn't come from WordPress.org, don't run it: it can install a different plugin\n"+
		"             that WordPress.org has under the same name.\n"+
		"             Result: akismet 5.0 → 5.7.2; home page 200\n"+
		`  DENIED     update_plugin {"plugin":"hello"}`+"\n"+
		"             Reason: invalid parameters: hello 1.7.2 has no update to install\n"+
		"  The findings below come from what each tool read the first time it ran, which may be before these\n"+
		"  changes.\n\nFindings from the rules\n")
}

// TestAskConfirmJSONOfARealUpdate: the JSON report's actions of the real
// update_plugin, against the stub site, which answers with output captured
// from the demo: a declined call, then the same update confirmed. The example
// of actions in docs/json-output.md is this test's output: keep the two in
// step.
func TestAskConfirmJSONOfARealUpdate(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(2, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(3, "submit_report", `{"summary":"akismet is updated."}`),
	)
	deps := askDeps{
		wire: wire, mutating: (*tools.Set).Mutating, stdin: typed("n", "y"),
		interactive: true, stderrTerminal: true,
	}
	opts := askOptions{config: s.config, approval: approvalFlag(domain.ApprovalConfirm), output: outputJSON}
	var stdout, stderr bytes.Buffer

	require.NoError(t, runAsk(t.Context(), opts, "Update akismet.", deps, &stdout, &stderr))

	var doc struct {
		Actions json.RawMessage `json:"actions"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &doc))
	var shown bytes.Buffer
	require.NoError(t, json.Indent(&shown, doc.Actions, "", "  "))
	t.Logf("actions:\n%s", shown.String())
	description := "Update the plugin akismet from 5.0 to 5.7.2.\nNo backup is made. " + strings.TrimPrefix(akismetAction, "Update the plugin akismet from 5.0 to 5.7.2. No backup is made. ")
	want, err := json.Marshal([]map[string]string{
		{
			"tool": "update_plugin", "description": description, "params": `{"plugin":"akismet"}`,
			"outcome": "denied", "reason": "the user declined it", "summary": "",
		},
		{
			"tool": "update_plugin", "description": description, "params": `{"plugin":"akismet"}`,
			"outcome": "performed", "reason": "", "summary": "akismet 5.0 → 5.7.2; home page 200",
		},
	})
	require.NoError(t, err)
	assert.JSONEq(t, string(want), string(doc.Actions))
	assert.Equal(t, 1, strings.Count(s.wpCalls(), "plugin update"), "only the confirmed call ran")
}

// TestAskConfirmDeclinedUpdateRunsNothing: a no runs nothing.
func TestAskConfirmDeclinedUpdateRunsNothing(t *testing.T) {
	s := newStubSite(t)
	newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(2, "submit_report", `{"summary":"The user declined the update."}`),
	)

	r := askUpdates(t, s, "n")

	require.NoError(t, r.err)
	assert.Contains(t, r.stderr, "\n  Action      "+akismetAction+"\n")
	assert.NotContains(t, s.wpCalls(), "plugin update")
	assert.NotContains(t, s.wpCalls(), "plugin get")
	assert.Contains(t, r.stdout, "\nChanges\n  No changes were made.\n"+
		`  DENIED     update_plugin {"plugin":"akismet"}`+"\n")
	assert.Contains(t, r.stdout, "             Reason: the user declined it\n")
}

// TestAskOffersUpdatePluginOnlyWhenApprovalAllows: ask offers the real tool
// with confirm and auto, and not with read-only.
func TestAskOffersUpdatePluginOnlyWhenApprovalAllows(t *testing.T) {
	s := newStubSite(t)
	for _, tt := range []struct {
		approval string
		offered  bool
	}{{"read-only", false}, {"confirm", true}, {"auto", true}} {
		t.Run(tt.approval, func(t *testing.T) {
			api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Nothing to do."}`))

			code, _, stderr := runCLI(t.Context(), "ask", "--approval", tt.approval, "--config", s.config, "Is it fine?")

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, tt.offered, strings.Contains(strings.Join(offered(api), " "), "update_plugin"))
		})
	}
}

// TestAuditNeverOffersUpdatePlugin: audit never offers the tool that changes
// the site, in any approval mode, to the model that investigates.
func TestAuditNeverOffersUpdatePlugin(t *testing.T) {
	s := newStubSite(t)
	for _, approval := range []string{"read-only", "confirm", "auto"} {
		t.Run(approval, func(t *testing.T) {
			api := newFakeClaude(t, toolUse(1, "submit_report", `{"summary":"Done.","explanations":[]}`))

			code, _, stderr := runCLI(t.Context(), "audit", "--approval", approval, "--config", s.config)

			require.Equal(t, 1, code, stderr)
			require.Positive(t, api.count(), "the model investigated")
			names := offered(api)
			assert.NotEmpty(t, names)
			assert.NotContains(t, names, "update_plugin")
			assert.NotContains(t, s.wpCalls(), "plugin update")
		})
	}
}

// TestAskUpdateInterruptedBeforeItStartsIsDenied: Ctrl-C while update_plugin
// reads the plugin list again, after the yes and before the update, runs
// nothing. The report records the call as denied, and says nothing about
// changes.
func TestAskUpdateInterruptedBeforeItStartsIsDenied(t *testing.T) {
	s := newStubSite(t)
	s.write("hang-second-list", "")
	newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(2, "submit_report", `{"summary":"Interrupted."}`),
	)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		s.waitFor("hanging")
		cancel()
	}()
	deps := askDeps{
		wire: wire, mutating: (*tools.Set).Mutating, stdin: typed("y"),
		interactive: true, stderrTerminal: true,
	}
	opts := askOptions{config: s.config, approval: approvalFlag(domain.ApprovalConfirm), failOn: failOnFlag(domain.SeverityCritical)}
	var stdout, stderr bytes.Buffer

	_ = runAsk(ctx, opts, "Update akismet.", deps, &stdout, &stderr)

	t.Logf("stderr:\n%s\nstdout:\n%s", stderr.String(), stdout.String())
	assert.Contains(t, stderr.String(), "Run it? Only y or yes runs it [y/N]: ", "the user said yes")
	assert.NotContains(t, s.wpCalls(), "plugin update")
	assert.Contains(t, stdout.String(), "\nChanges\n  No changes were made.\n"+
		`  DENIED     update_plugin {"plugin":"akismet"}`+"\n")
	assert.Contains(t, stdout.String(), "Reason: The update did not run: the run had ended.\n")
	assert.NotContains(t, stdout.String(), "may be before these changes")
}

// TestAskSaysOnCtrlCThatAnUpdateRunsToItsEnd: after Ctrl-C, a plugin update
// runs to its end, up to 5 minutes and its runner's grace, then its checks,
// up to another minute, and the run reports afterwards. So an ask that offers
// changes says so on standard error once, at the first signal, without a
// bound that the update and its checks could pass. One that offers none says
// nothing.
func TestAskSaysOnCtrlCThatAnUpdateRunsToItsEnd(t *testing.T) {
	assert.Equal(t, "Interrupted: finishing the current step. If a plugin update is running, it finishes first, "+
		"with its checks, which can take a few minutes. Press Ctrl-C again to quit without the report.", interruptNotice)

	for _, tt := range []struct {
		approval     domain.Approval
		call, params string
		want         int
	}{
		{domain.ApprovalAuto, "update_plugin", `{"plugin":"akismet"}`, 1},
		{domain.ApprovalReadOnly, "list_plugins", `{}`, 0},
	} {
		t.Run(tt.approval.String(), func(t *testing.T) {
			s := newStubSite(t)
			s.write("hang", "")
			newFakeClaude(t, toolUse(1, tt.call, tt.params), toolUse(2, "submit_report", `{"summary":"Stopped."}`))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				s.waitFor("hanging")
				cancel()
			}()
			deps := askDeps{wire: wire, mutating: (*tools.Set).Mutating, stdin: typed(), interactive: true, stderrTerminal: true}
			opts := askOptions{config: s.config, approval: approvalFlag(tt.approval), failOn: failOnFlag(domain.SeverityCritical)}
			var stdout, stderr bytes.Buffer

			_ = runAsk(ctx, opts, "Update akismet.", deps, &stdout, &stderr)

			t.Logf("stderr:\n%s", stderr.String())
			assert.Equal(t, tt.want, strings.Count(stderr.String(), interruptNotice+"\n"))
		})
	}
}

// TestAskUpdateThatCantBeDescribedIsDenied: when update_plugin's Describe
// fails for a reason other than invalid parameters, here the site's code
// crashing, the call is denied with the reason, and no question is shown.
func TestAskUpdateThatCantBeDescribedIsDenied(t *testing.T) {
	s := newStubSite(t)
	s.write("crash", "")
	newFakeClaude(t,
		toolUse(1, "update_plugin", `{"plugin":"akismet"}`),
		toolUse(2, "submit_report", `{"summary":"The site crashes."}`),
	)

	r := askUpdates(t, s, "y")

	require.NoError(t, r.err)
	assert.NotContains(t, r.stderr, "Run it?", "no question")
	assert.NotContains(t, s.wpCalls(), "plugin update")
	assert.Contains(t, r.stdout, "\nChanges\n  No changes were made.\n"+
		`  DENIED     update_plugin {"plugin":"akismet"}`+"\n"+
		"             Reason: describing it failed: The site's code crashes when WordPress loads (")
	assert.Contains(t, strings.Join(strings.Fields(r.stdout), " "),
		"so wp-agent updates no plugin on it. Fix the crash first, or update the plugin by hand.")
}
