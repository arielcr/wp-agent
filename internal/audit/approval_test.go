package audit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/rules"
	"github.com/arielcr/wp-agent/internal/tools"
)

var approvals = []domain.Approval{domain.ApprovalReadOnly, domain.ApprovalConfirm, domain.ApprovalAuto}

// toolNames are the names of the tools of a request.
func toolNames(req agent.Request) []string {
	var names []string
	for _, spec := range req.Tools {
		names = append(names, spec.Name)
	}
	return names
}

// askChanging is an Auditor for an ask with the approval, the confirmer and
// one mutating tool.
func askChanging(model agent.Model, approval domain.Approval, confirmer agent.Confirmer, mutating ...agent.Tool) *Auditor {
	return New(Config{
		Site:     domain.SiteRef{Name: "demo", URL: "http://localhost:8080"},
		Baseline: asTools(goodBaseline()), Rules: rules.All(clock), Model: model, Now: clock,
		Approval: approval, Confirmer: confirmer, Mutating: mutating,
	})
}

// TestAuditNeverOffersMutatingTools: audit offers no mutating tool in any
// approval mode, and a call to one never runs.
func TestAuditNeverOffersMutatingTools(t *testing.T) {
	for _, approval := range approvals {
		t.Run(approval.String(), func(t *testing.T) {
			tool := newChangingTool("Update acme.")
			confirmer := &fakeConfirmer{answers: []bool{true}}
			model := script(t, calls("update_plugin", `{"plugin":"acme"}`), submit(validReport))

			report := New(Config{
				Baseline: asTools(oldPHPBaseline()), Rules: rules.All(clock), Model: model, Now: clock,
				Approval: approval, Confirmer: confirmer, Mutating: []agent.Tool{tool},
			}).Audit(t.Context())

			require.Len(t, model.requests, 2)
			assert.NotContains(t, toolNames(model.requests[0]), "update_plugin")
			assert.Equal(t, systemPrompt, model.requests[0].System)
			kind, _ := errorOf(t, model.firstResults()[0])
			assert.Equal(t, domain.KindUnknownTool, kind)
			assert.Zero(t, tool.calls)
			assert.Empty(t, confirmer.asked)
			assert.Empty(t, report.Actions)
			assert.False(t, report.MutatingOffered)
		})
	}
}

// TestAuditNeverOffersUpdatePlugin: the real update_plugin, from the tools of
// a site, is never in an audit's tool list, in any approval mode, and a call
// of it is an unknown tool.
func TestAuditNeverOffersUpdatePlugin(t *testing.T) {
	for _, approval := range approvals {
		t.Run(approval.String(), func(t *testing.T) {
			set := tools.New(tools.Env{})
			model := script(t, calls("update_plugin", `{"plugin":"akismet"}`), submit(validReport))

			report := New(Config{
				Baseline: asTools(oldPHPBaseline()), Investigation: set.Investigation(), Rules: rules.All(clock), Model: model, Now: clock,
				Approval: approval, Confirmer: &fakeConfirmer{answers: []bool{true}}, Mutating: set.Mutating(),
			}).Audit(t.Context())

			require.Len(t, model.requests, 2)
			assert.NotContains(t, toolNames(model.requests[0]), "update_plugin")
			kind, _ := errorOf(t, model.firstResults()[0])
			assert.Equal(t, domain.KindUnknownTool, kind)
			assert.Empty(t, report.Actions)
		})
	}
}

// TestAuditBaselineRunsNoMutatingTool: even a mutating tool put in the
// baseline by mistake doesn't run in an audit.
func TestAuditBaselineRunsNoMutatingTool(t *testing.T) {
	tool := newChangingTool("Update acme.")
	baseline := append(asTools(goodBaseline()), tool)

	report := New(Config{Baseline: baseline, Rules: rules.All(clock), Now: clock}).Audit(t.Context())

	assert.Zero(t, tool.calls)
	assert.Equal(t, 8, report.Checks, "the mutating tool is not a check that ran")
}

func TestAskOffersMutatingToolsOnlyWhenApprovalAllows(t *testing.T) {
	var systems []string
	for _, approval := range approvals {
		t.Run(approval.String(), func(t *testing.T) {
			model := script(t, submit(`{"summary":"s"}`))

			report := askChanging(model, approval, &fakeConfirmer{}, newChangingTool("Update acme.")).Ask(t.Context(), "Update acme?")

			names := toolNames(model.requests[0])
			system := model.requests[0].System
			systems = append(systems, system)
			if approval == domain.ApprovalReadOnly {
				assert.NotContains(t, names, "update_plugin")
				assert.Equal(t, askSystemPrompt, system, "the read-only prompt, and its cache, are unchanged")
				assert.False(t, report.MutatingOffered)
				return
			}
			assert.Contains(t, names, "update_plugin")
			assert.True(t, report.MutatingOffered)
			assert.True(t, strings.HasPrefix(system, askSystemPrompt[:len(askPromptBase)]), "the shared part comes first, as in read-only")
			assert.Contains(t, system, "Besides the read-only tools, this run offers tools that change the site, and their descriptions say so.")
			assert.Contains(t, system, "A call that isn't run returns a denied error and changes nothing: "+
				"don't call it again unless the error says to, and say in your answer what wasn't done.",
				"a denial for versions that changed asks for the call again")
			if approval == domain.ApprovalConfirm {
				assert.Contains(t, system, "Call one only when the user's question asks for that change. The user approves each call before it runs.")
			} else {
				assert.Contains(t, system, "For this run, the user allowed them to run without asking: nobody confirms a call. "+
					"So make only the changes that the user's question asks for.")
				assert.NotContains(t, system, "approv", "auto asks for no approval")
			}
			assert.NotContains(t, system, "Every tool is read-only")
			assert.NotContains(t, system, "demo", "no site in the system prompt, so the cached prefix holds")
		})
	}
	require.Len(t, systems, 3)
	assert.NotEqual(t, systems[1], systems[2], "confirm and auto each have their own system prompt")
	assert.Equal(t, []string{askConfirmPrompt, askAutoPrompt}, systems[1:], "each one constant, so it is cached from run to run")
}

// TestAskConfirmsEachChange follows a mutating call through the whole ask:
// the recorder's wrapper, its Describe, the approval, the tool and the
// report. The first call is confirmed and the second declined.
func TestAskConfirmsEachChange(t *testing.T) {
	tool := newChangingTool("Update acme from 1.2 to 1.3 on demo.\x1b[2J No backup is made. token=" + secret)
	confirmer := &fakeConfirmer{answers: []bool{true, false}}
	model := script(t,
		calls("update_plugin", `{"plugin":"acme"}`),
		calls("update_plugin", `{ "plugin" : "hello", "note": "password=`+secret+`" }`),
		submit(`{"summary":"I updated acme, and you declined hello."}`),
	)

	report := askChanging(model, domain.ApprovalConfirm, confirmer, tool).Ask(t.Context(), "Update acme and hello")

	const clean = "Update acme from 1.2 to 1.3 on demo. No backup is made. token=[redacted]"
	require.Len(t, confirmer.asked, 2, "every call is asked about")
	assert.Equal(t, "update_plugin", confirmer.asked[0].Tool)
	assert.Equal(t, clean, confirmer.asked[0].Description, "Describe reaches the approval through the recorder's wrapper, cleaned")
	assert.JSONEq(t, `{"plugin":"acme"}`, string(confirmer.asked[0].Params))
	assert.Equal(t, 1, tool.calls, "only the confirmed call ran")

	assert.Equal(t, []domain.Action{
		{
			Tool: "update_plugin", Description: clean, Params: `{"plugin":"acme"}`,
			Outcome: domain.ActionPerformed, Summary: "acme 1.3.0 is installed",
		},
		{
			Tool: "update_plugin", Description: clean, Params: `{"plugin":"hello","note":"password=[redacted]"}`,
			Outcome: domain.ActionDenied, Reason: "the user declined it",
		},
	}, report.Actions)
	assert.True(t, report.MutatingOffered)
	assert.Equal(t, 1, report.Checks, "a denied call read nothing")
	assert.Equal(t, "I updated acme, and you declined hello.", report.Summary)
}

func TestAskRecordsEveryOutcome(t *testing.T) {
	tests := []struct {
		name     string
		approval domain.Approval
		tool     func() *changingTool
		confirm  *fakeConfirmer
		want     domain.Action
	}{
		{
			name: "auto runs it", approval: domain.ApprovalAuto,
			tool:    func() *changingTool { return newChangingTool("Update acme.") },
			confirm: &fakeConfirmer{},
			want:    domain.Action{Tool: "update_plugin", Description: "Update acme.", Params: `{}`, Outcome: domain.ActionPerformed, Summary: "acme 1.3.0 is installed"},
		},
		{
			name: "the tool fails", approval: domain.ApprovalAuto,
			tool: func() *changingTool {
				c := newChangingTool("Update acme.")
				c.fakeTool.err = &domain.ToolError{Kind: domain.KindFailed, Message: "the update failed: password=" + secret}
				return c
			},
			confirm: &fakeConfirmer{},
			want:    domain.Action{Tool: "update_plugin", Description: "Update acme.", Params: `{}`, Outcome: domain.ActionFailed, Reason: "the update failed: password=[redacted]"},
		},
		{
			name: "Describe refuses the parameters", approval: domain.ApprovalConfirm,
			tool: func() *changingTool {
				c := newChangingTool("")
				c.err = &domain.ToolError{Kind: domain.KindInvalidParams, Message: "acme is not installed, token=" + secret}
				return c
			},
			confirm: &fakeConfirmer{answers: []bool{true}},
			want: domain.Action{
				Tool: "update_plugin", Params: `{}`, Outcome: domain.ActionDenied,
				Reason: "invalid parameters: acme is not installed, token=[redacted]",
			},
		},
		{
			name: "Describe fails", approval: domain.ApprovalConfirm,
			tool: func() *changingTool {
				c := newChangingTool("")
				c.err = &domain.ToolError{Kind: domain.KindTimeout, Message: "WP-CLI timed out"}
				return c
			},
			confirm: &fakeConfirmer{answers: []bool{true}},
			want: domain.Action{
				Tool: "update_plugin", Params: `{}`, Outcome: domain.ActionDenied,
				Reason: "describing it failed: WP-CLI timed out",
			},
		},
		{
			// It ends the run, and nothing ran.
			name: "Describe loses the connection", approval: domain.ApprovalConfirm,
			tool: func() *changingTool {
				c := newChangingTool("")
				c.err = &domain.ToolError{Kind: domain.KindConnectionLost, Message: "The SSH connection to example-host was lost."}
				return c
			},
			confirm: &fakeConfirmer{answers: []bool{true}},
			want: domain.Action{
				Tool: "update_plugin", Params: `{}`, Outcome: domain.ActionDenied,
				Reason: "describing it failed: The SSH connection to example-host was lost.",
			},
		},
		{
			name: "the tool refuses the parameters", approval: domain.ApprovalAuto,
			tool: func() *changingTool {
				c := newChangingTool("Update acme.")
				c.fakeTool.err = &domain.ToolError{Kind: domain.KindInvalidParams, Message: "acme has no update"}
				return c
			},
			confirm: &fakeConfirmer{},
			want: domain.Action{
				Tool: "update_plugin", Description: "Update acme.", Params: `{}`, Outcome: domain.ActionDenied,
				Reason: "invalid parameters: acme has no update",
			},
		},
		{
			// A lost connection keeps its kind, which ends the run, but the
			// call changed nothing, and the record says so.
			name: "the connection is lost before anything changed", approval: domain.ApprovalAuto,
			tool: func() *changingTool {
				c := newChangingTool("Update acme.")
				c.fakeTool.err = &domain.ToolError{
					Kind: domain.KindConnectionLost, NothingRan: true,
					Message: "The update did not run: the plugin list couldn't be read again: the connection to example-host was lost, token=" + secret,
				}
				return c
			},
			confirm: &fakeConfirmer{},
			want: domain.Action{
				Tool: "update_plugin", Description: "Update acme.", Params: `{}`, Outcome: domain.ActionDenied,
				Reason: "The update did not run: the plugin list couldn't be read again: the connection to example-host was lost, token=[redacted]",
			},
		},
		{
			// A connection lost while the change ran leaves its outcome
			// unknown: it may have finished, so the call is failed, and the
			// kind still ends the run.
			name: "the connection is lost while the change runs", approval: domain.ApprovalAuto,
			tool: func() *changingTool {
				c := newChangingTool("Update acme.")
				c.fakeTool.err = &domain.ToolError{
					Kind:    domain.KindConnectionLost,
					Message: "The outcome of the update of acme from 1.2 to 1.3 is unknown: the connection to the site was lost while it ran.",
				}
				return c
			},
			confirm: &fakeConfirmer{},
			want: domain.Action{
				Tool: "update_plugin", Description: "Update acme.", Params: `{}`, Outcome: domain.ActionFailed,
				Reason: "The outcome of the update of acme from 1.2 to 1.3 is unknown: the connection to the site was lost while it ran.",
			},
		},
		{
			name: "no answer", approval: domain.ApprovalConfirm,
			tool:    func() *changingTool { return newChangingTool("Update acme.") },
			confirm: &fakeConfirmer{err: errors.New("cannot ask for approval in a non-interactive run")},
			want: domain.Action{
				Tool: "update_plugin", Description: "Update acme.", Params: `{}`, Outcome: domain.ActionDenied,
				Reason: "cannot ask for approval in a non-interactive run",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := script(t, calls("update_plugin", `{}`), submit(`{"summary":"s"}`))

			report := askChanging(model, tt.approval, tt.confirm, tt.tool()).Ask(t.Context(), "Update acme")

			assert.Equal(t, []domain.Action{tt.want}, report.Actions)
		})
	}
}

func TestAskDeniesChangesOnceInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tool := newChangingTool("Update acme.")
	fakes := goodBaseline()
	fakes[2].hook = func(context.Context) { cancel() } // list_plugins
	model := script(t, calls("list_plugins", `{}`, "update_plugin", `{"plugin":"acme"}`))

	report := New(Config{
		Site: domain.SiteRef{Name: "demo"}, Baseline: asTools(fakes), Rules: rules.All(clock), Model: model, Now: clock,
		Approval: domain.ApprovalAuto, Mutating: []agent.Tool{tool},
	}).Ask(ctx, "Update acme")

	assert.Zero(t, tool.calls)
	require.Len(t, report.Actions, 1)
	assert.Equal(t, domain.ActionDenied, report.Actions[0].Outcome)
	assert.Equal(t, "the run was interrupted", report.Actions[0].Reason)
	assert.Equal(t, "incomplete", report.Investigation.Status)
}

// TestAskActionKeepsWhatTheQuestionShowed: the report keeps a description
// and a reason up to the cap of the question's description, so it shows no
// more and no less than the user saw. A reason can give the command to go
// back, with its caveat.
func TestAskActionKeepsWhatTheQuestionShowed(t *testing.T) {
	whole := strings.Repeat("acme ", domain.MaxActionText/5-1) + "acme!"
	require.Len(t, []rune(whole), domain.MaxActionText)
	tool := newChangingTool(whole)
	tool.fakeTool.err = &domain.ToolError{Kind: domain.KindFailed, Message: whole}
	model := script(t, calls("update_plugin", `{}`), submit(`{"summary":"s"}`))

	report := askChanging(model, domain.ApprovalAuto, nil, tool).Ask(t.Context(), "Update acme")

	require.Len(t, report.Actions, 1)
	assert.Equal(t, whole, report.Actions[0].Description)
	assert.Equal(t, domain.ActionFailed, report.Actions[0].Outcome)
	assert.Equal(t, whole, report.Actions[0].Reason)
}

func TestAskActionTextsAreCapped(t *testing.T) {
	tool := newChangingTool(strings.Repeat("Update acme. ", 1000))
	model := script(t, calls("update_plugin", `{"plugin":"`+strings.Repeat("a", 5000)+`"}`), submit(`{"summary":"s"}`))

	report := askChanging(model, domain.ApprovalAuto, nil, tool).Ask(t.Context(), "Update acme")

	require.Len(t, report.Actions, 1)
	assert.LessOrEqual(t, len([]rune(report.Actions[0].Description)), domain.MaxActionText)
	assert.LessOrEqual(t, len([]rune(report.Actions[0].Params)), 500)
	assert.True(t, strings.HasSuffix(report.Actions[0].Params, "…"))
}

func TestAskWithoutChangesHasNoActions(t *testing.T) {
	model := script(t, submit(`{"summary":"s"}`))

	report := askChanging(model, domain.ApprovalConfirm, &fakeConfirmer{}, newChangingTool("Update acme.")).Ask(t.Context(), "q")

	assert.NotNil(t, report.Actions)
	assert.Empty(t, report.Actions)
	assert.True(t, report.MutatingOffered)
}

// TestAskActionParamsAreCleanedValueByValue: the parameters come from the
// model, and JSON escapes can spell a control character or a secret that no
// pattern sees in the raw text. So each key and string is decoded and cleaned,
// in order and with nothing dropped, before the text is capped.
func TestAskActionParamsAreCleanedValueByValue(t *testing.T) {
	raw := `{"plugin":"acme\u001b[2J\u202e","note":"password\u003d` + secret + `","n\u001bote":1.50,"plugin":"twice","list":[true,null,"tok\u0065n=` + secret + `"]}`
	model := script(t, calls("update_plugin", raw), submit(`{"summary":"s"}`))

	report := askChanging(model, domain.ApprovalAuto, nil, newChangingTool("Update acme.")).Ask(t.Context(), "Update acme")

	require.Len(t, report.Actions, 1)
	got := report.Actions[0].Params
	assert.Equal(t, `{"plugin":"acme","note":"password=[redacted]","note":1.50,"plugin":"twice","list":[true,null,"token=[redacted]"]}`, got,
		"cleaned value by value, in order, duplicates kept")
	assert.NotContains(t, got, `\u`)
	assert.NotContains(t, got, secret)
}
