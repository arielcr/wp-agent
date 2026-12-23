package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// describingTool is a mutating fakeTool with the optional Describe method.
type describingTool struct {
	fakeTool
	describe func(ctx context.Context, params json.RawMessage) (string, error)
	// described counts the calls of Describe.
	described int
}

func (d *describingTool) Describe(ctx context.Context, params json.RawMessage) (string, error) {
	d.described++
	return d.describe(ctx, params)
}

func newDescribingTool(text string, err error) *describingTool {
	return &describingTool{
		fakeTool: fakeTool{name: "update_plugin", perm: domain.PermissionMutating, result: Result{Content: "updated", Summary: "acme 1.3.0"}},
		describe: func(context.Context, json.RawMessage) (string, error) { return text, err },
	}
}

// recordedEvents returns an OnTool that keeps every event, and the events.
func recordedEvents() (func(ToolEvent), *[]ToolEvent) {
	var events []ToolEvent
	return func(e ToolEvent) { events = append(events, e) }, &events
}

// eventOf returns the event of the named tool, and fails when there is not
// exactly one.
func eventOf(t *testing.T, events []ToolEvent, name string) ToolEvent {
	t.Helper()
	var found []ToolEvent
	for _, e := range events {
		if e.Name == name {
			found = append(found, e)
		}
	}
	require.Len(t, found, 1, "events of %s", name)
	return found[0]
}

// TestMutatingCallIsDeniedOnceTheRunHasEnded checks the deferred item of
// Milestone 3: after Ctrl-C or the timeout the loop finishes its turn, and a
// mutating call in it must never run, in any mode, whatever the user answers.
func TestMutatingCallIsDeniedOnceTheRunHasEnded(t *testing.T) {
	tests := []struct {
		name     string
		approval domain.Approval
		// confirm is the confirmer's behavior. cancel ends the run.
		confirm func(ctx context.Context, cancel context.CancelFunc) (bool, error)
		// endBefore ends the run in the read-only call that comes first in the
		// same turn, before the mutating call.
		endBefore  bool
		wantAsked  int
		wantReason string
	}{
		{
			name:     "cancelled while the confirmer waits",
			approval: domain.ApprovalConfirm,
			confirm: func(ctx context.Context, cancel context.CancelFunc) (bool, error) {
				go cancel()
				<-ctx.Done()
				return false, ctx.Err()
			},
			wantAsked: 1, wantReason: "the run was interrupted",
		},
		{
			name:     "a yes that comes after the cancel, while the confirmer waits",
			approval: domain.ApprovalConfirm,
			confirm: func(ctx context.Context, cancel context.CancelFunc) (bool, error) {
				go cancel()
				<-ctx.Done()
				return true, nil
			},
			wantAsked: 1, wantReason: "the run was interrupted",
		},
		{
			name:     "cancelled after the confirmer answered yes, before the call runs",
			approval: domain.ApprovalConfirm,
			confirm: func(_ context.Context, cancel context.CancelFunc) (bool, error) {
				cancel()
				return true, nil
			},
			wantAsked: 1, wantReason: "the run was interrupted",
		},
		{
			name:      "confirm, with the run ended before the call: no prompt at all",
			approval:  domain.ApprovalConfirm,
			confirm:   func(context.Context, context.CancelFunc) (bool, error) { return true, nil },
			endBefore: true, wantAsked: 0, wantReason: "the run was interrupted",
		},
		{
			name:      "auto, with the run ended before the call",
			approval:  domain.ApprovalAuto,
			endBefore: true, wantReason: "the run was interrupted",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			mutating := newDescribingTool("Update acme from 1.2 to 1.3.", nil)
			first := &fakeTool{name: "list_plugins"}
			if tt.endBefore {
				first.hook = func(context.Context) { cancel() }
			}
			asked := 0
			confirmer := confirmerFunc(func(ctx context.Context, _ Action) (bool, error) {
				asked++
				if tt.confirm == nil {
					t.Error("auto must not ask")
					return true, nil
				}
				return tt.confirm(ctx, cancel)
			})
			onTool, events := recordedEvents()
			model := &scriptedModel{t: t, responses: []Response{
				callResponse(call("1", "list_plugins"), ToolCall{ID: "2", Name: "update_plugin", Params: json.RawMessage(`{"plugin":"acme"}`)}),
			}}
			l := newLoopWith(t, Config{
				Model: model, Tools: []Tool{first, mutating}, Approval: tt.approval, Confirmer: confirmer, OnTool: onTool,
			})

			out := l.Run(ctx, "sys", "ask")

			assert.Empty(t, mutating.params, "a mutating call never runs once the run has ended")
			assert.Equal(t, tt.wantAsked, asked)
			if tt.endBefore {
				assert.Zero(t, mutating.described, "nothing is asked of the tool either")
			}
			e := eventOf(t, *events, "update_plugin")
			assert.True(t, e.Mutating)
			assert.Equal(t, tt.wantReason, e.Denied)
			assert.Equal(t, domain.KindDenied, domain.KindOf(e.Err))
			assert.EqualError(t, e.Err, "this action was not run: "+tt.wantReason)
			assert.Equal(t, "interrupted", out.Reason)
			assert.Len(t, model.requests, 1)
		})
	}
}

// TestMutatingCallIsDeniedWhenTimeRunsOutWhileItWaits: the time spent
// waiting for an answer counts, and a yes that comes after it ran out denies.
func TestMutatingCallIsDeniedWhenTimeRunsOutWhileItWaits(t *testing.T) {
	mutating := newDescribingTool("Update acme.", nil)
	confirmer := confirmerFunc(func(ctx context.Context, _ Action) (bool, error) {
		<-ctx.Done()
		return true, nil
	})
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(call("1", "update_plugin")),
		textResponse("I could not update it."),
	}}
	l := newLoopWith(t, Config{
		Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalConfirm, Confirmer: confirmer,
		Limits: Limits{Timeout: 200 * time.Millisecond}, OnTool: onTool,
	})

	l.Run(t.Context(), "sys", "ask")

	assert.Empty(t, mutating.params)
	e := eventOf(t, *events, "update_plugin")
	assert.Equal(t, "time ran out", e.Denied)
}

func TestDescribeFillsTheActionDescription(t *testing.T) {
	for _, approval := range []domain.Approval{domain.ApprovalConfirm, domain.ApprovalAuto} {
		t.Run(approval.String(), func(t *testing.T) {
			mutating := newDescribingTool("Update acme from 1.2 to 1.3 on demo. No backup is made.", nil)
			var gotParams json.RawMessage
			mutating.describe = func(_ context.Context, params json.RawMessage) (string, error) {
				gotParams = params
				return "Update acme from 1.2 to 1.3 on demo. No backup is made.", nil
			}
			confirmer := &fakeConfirmer{answer: true}
			onTool, events := recordedEvents()
			model := &scriptedModel{t: t, responses: []Response{
				callResponse(ToolCall{ID: "1", Name: "update_plugin", Params: json.RawMessage(`{"plugin":"acme"}`)}),
				textResponse("done"),
			}}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: approval, Confirmer: confirmer, OnTool: onTool})

			l.Run(t.Context(), "sys", "ask")

			assert.JSONEq(t, `{"plugin":"acme"}`, string(gotParams))
			if approval == domain.ApprovalConfirm {
				require.Len(t, confirmer.actions, 1)
				assert.Equal(t, Action{
					Tool: "update_plugin", Description: "Update acme from 1.2 to 1.3 on demo. No backup is made.", Params: json.RawMessage(`{"plugin":"acme"}`),
				}, confirmer.actions[0])
			} else {
				assert.Empty(t, confirmer.actions, "auto asks nothing")
			}
			assert.Len(t, mutating.params, 1)
			e := eventOf(t, *events, "update_plugin")
			assert.True(t, e.Mutating)
			assert.Equal(t, "Update acme from 1.2 to 1.3 on demo. No backup is made.", e.Description)
			assert.Empty(t, e.Denied)
			assert.Equal(t, "acme 1.3.0", e.Summary)
			require.NoError(t, e.Err)
		})
	}
}

func TestDescribeThatFailsDeniesTheCall(t *testing.T) {
	failed := &domain.ToolError{Kind: domain.KindFailed, Message: "WP-CLI could not read the updates"}
	tests := []struct {
		name       string
		text       string
		err        error
		wantDenied string
	}{
		{"an error", "ignored", failed, "describing it failed: WP-CLI could not read the updates"},
		{"no text", " \n", nil, "describing it failed: the tool said nothing about what it would do"},
	}
	for _, tt := range tests {
		for _, approval := range []domain.Approval{domain.ApprovalConfirm, domain.ApprovalAuto} {
			t.Run(tt.name+", "+approval.String(), func(t *testing.T) {
				mutating := newDescribingTool(tt.text, tt.err)
				confirmer := &fakeConfirmer{answer: true}
				onTool, events := recordedEvents()
				model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
				l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: approval, Confirmer: confirmer, OnTool: onTool})

				l.Run(t.Context(), "sys", "ask")

				assert.Empty(t, mutating.params)
				assert.Empty(t, confirmer.actions, "nothing is asked about a call that can't be described")
				e := eventOf(t, *events, "update_plugin")
				assert.Equal(t, tt.wantDenied, e.Denied)
				assert.Equal(t, domain.KindDenied, domain.KindOf(e.Err))
				results := model.requests[1].Messages[2].Results
				require.Len(t, results, 1)
				assert.True(t, results[0].IsError)
				assert.Contains(t, results[0].Content, `"kind":"denied"`)
				assert.Contains(t, results[0].Content, "this action was not run: "+tt.wantDenied)
			})
		}
	}
}

// TestDescribeThatLosesTheConnectionEndsTheRun: a lost connection while the
// call is described keeps its kind, which ends the run at once, as every
// later call would fail too. Nothing ran, and the error says so, so the
// report records the call as denied.
func TestDescribeThatLosesTheConnectionEndsTheRun(t *testing.T) {
	for _, approval := range []domain.Approval{domain.ApprovalConfirm, domain.ApprovalAuto} {
		t.Run(approval.String(), func(t *testing.T) {
			lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "The SSH connection to example-host was lost."}
			mutating := newDescribingTool("ignored", lost)
			confirmer := &fakeConfirmer{answer: true}
			onTool, events := recordedEvents()
			model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: approval, Confirmer: confirmer, OnTool: onTool})

			out := l.Run(t.Context(), "sys", "ask")

			assert.Empty(t, mutating.params)
			assert.Empty(t, confirmer.actions, "nothing is asked")
			assert.Equal(t, reasonConnLost, out.Reason, "the run ends")
			assert.Len(t, model.requests, 1, "the model isn't called again")
			e := eventOf(t, *events, "update_plugin")
			assert.Equal(t, domain.KindConnectionLost, domain.KindOf(e.Err))
			var te *domain.ToolError
			require.True(t, errors.As(e.Err, &te))
			assert.True(t, te.NothingRan, "the record says nothing ran")
			assert.Equal(t, "this action was not run: describing it failed: The SSH connection to example-host was lost.", e.Err.Error())
			assert.Equal(t, "describing it failed: The SSH connection to example-host was lost.", e.Denied)
		})
	}
}

func TestDescribeThatPanicsDeniesTheCall(t *testing.T) {
	const secret = "s3cr3t-value"
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	mutating := newDescribingTool("", nil)
	mutating.describe = func(context.Context, json.RawMessage) (string, error) { panic("password=" + secret) }
	confirmer := &fakeConfirmer{answer: true}
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalConfirm, Confirmer: confirmer, Logger: log, OnTool: onTool})

	out := l.Run(t.Context(), "sys", "ask")

	assert.Empty(t, mutating.params)
	assert.Empty(t, confirmer.actions)
	e := eventOf(t, *events, "update_plugin")
	assert.Equal(t, `describing it failed: internal error in tool "update_plugin", please report it as a bug`, e.Denied)
	assert.NotContains(t, e.Err.Error(), secret)
	assert.NotContains(t, logs.String(), secret, "the panic value can hold site data")
	assert.Contains(t, logs.String(), "panic_type=string")
	assert.Equal(t, "end", out.Text, "the run goes on")
}

func TestConfirmerErrorIsTheReason(t *testing.T) {
	mutating := newDescribingTool("Update acme.", nil)
	confirmer := &fakeConfirmer{err: errors.New("cannot ask for approval in a non-interactive run")}
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalConfirm, Confirmer: confirmer, OnTool: onTool})

	l.Run(t.Context(), "sys", "ask")

	assert.Empty(t, mutating.params)
	e := eventOf(t, *events, "update_plugin")
	assert.Equal(t, "cannot ask for approval in a non-interactive run", e.Denied)
	assert.EqualError(t, e.Err, "this action was not run: cannot ask for approval in a non-interactive run")
}

// TestDenialAlwaysHasAReason: an empty reason would read as a call that ran.
func TestDenialAlwaysHasAReason(t *testing.T) {
	mutating := newDescribingTool("Update acme.", nil)
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalConfirm, Confirmer: &fakeConfirmer{err: errors.New("")}, OnTool: onTool})

	l.Run(t.Context(), "sys", "ask")

	assert.Empty(t, mutating.params)
	assert.Equal(t, "it was not approved", eventOf(t, *events, "update_plugin").Denied)
}

func TestDeclinedCallSaysSo(t *testing.T) {
	mutating := newDescribingTool("Update acme.", nil)
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalConfirm, Confirmer: &fakeConfirmer{}, OnTool: onTool})

	l.Run(t.Context(), "sys", "ask")

	assert.Empty(t, mutating.params)
	e := eventOf(t, *events, "update_plugin")
	assert.Equal(t, "the user declined it", e.Denied)
	assert.Equal(t, "Update acme.", e.Description)
}

// TestToolEventsOfReadOnlyCalls: only a mutating call carries what the
// approval saw.
func TestToolEventsOfReadOnlyCalls(t *testing.T) {
	failing := &fakeTool{name: "find_in_code", err: &domain.ToolError{Kind: domain.KindDenied, Message: "search limit reached"}}
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "list_plugins"), call("2", "find_in_code")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{&fakeTool{name: "list_plugins"}, failing}, OnTool: onTool})

	l.Run(t.Context(), "sys", "ask")

	for _, name := range []string{"list_plugins", "find_in_code"} {
		e := eventOf(t, *events, name)
		assert.False(t, e.Mutating, name)
		assert.Empty(t, e.Description, name)
		assert.Empty(t, e.Denied, "a tool's own refusal is not the approval's")
	}
}

// TestMutatingCallOnTheFinalTurnIsDenied: after the last-step notice the model
// must submit, and the last call keeps the time that is left, so a change then
// is denied, in every mode, before anything is asked.
func TestMutatingCallOnTheFinalTurnIsDenied(t *testing.T) {
	for _, approval := range []domain.Approval{domain.ApprovalConfirm, domain.ApprovalAuto} {
		t.Run(approval.String(), func(t *testing.T) {
			mutating := newDescribingTool("Update acme.", nil)
			confirmer := &fakeConfirmer{answer: true}
			onTool, events := recordedEvents()
			model := &scriptedModel{t: t, responses: []Response{
				callResponse(call("1", "list_plugins")),
				callResponse(ToolCall{ID: "2", Name: "update_plugin", Params: json.RawMessage(`{"plugin":"acme"}`)}),
			}}
			l := newLoopWith(t, Config{
				Model: model, Tools: []Tool{&fakeTool{name: "list_plugins"}, mutating}, Approval: approval, Confirmer: confirmer,
				Limits: Limits{MaxIterations: 2}, OnTool: onTool,
			})

			out := l.Run(t.Context(), "sys", "ask")

			msgs := model.requests[1].Messages
			require.Contains(t, msgs[len(msgs)-1].Results[0].Content, LastStepNotice, "the second turn is the final one")
			assert.Empty(t, mutating.params)
			assert.Zero(t, mutating.described, "nothing is asked of the tool")
			assert.Empty(t, confirmer.actions, "nothing is asked of the user")
			e := eventOf(t, *events, "update_plugin")
			assert.Equal(t, "the run is ending", e.Denied)
			assert.EqualError(t, e.Err, "this action was not run: the run is ending")
			assert.Equal(t, "iteration limit", out.Reason)
		})
	}
}

// TestInvalidParametersReachTheModelAsSuch: a call whose parameters the tool
// refuses, in Describe or in Execute, did nothing. The model gets
// invalid_params, so it can correct the call, and the event says it didn't
// run.
func TestInvalidParametersReachTheModelAsSuch(t *testing.T) {
	invalid := &domain.ToolError{Kind: domain.KindInvalidParams, Message: "the plugin acme is not installed"}
	tests := []struct {
		name string
		tool func() *describingTool
	}{
		{"in Describe", func() *describingTool { return newDescribingTool("", invalid) }},
		{"in Execute", func() *describingTool {
			d := newDescribingTool("Update acme.", nil)
			d.err = invalid
			return d
		}},
	}
	for _, tt := range tests {
		for _, approval := range []domain.Approval{domain.ApprovalConfirm, domain.ApprovalAuto} {
			t.Run(tt.name+", "+approval.String(), func(t *testing.T) {
				mutating := tt.tool()
				onTool, events := recordedEvents()
				model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
				l := newLoopWith(t, Config{
					Model: model, Tools: []Tool{mutating}, Approval: approval, Confirmer: &fakeConfirmer{answer: true}, OnTool: onTool,
				})

				l.Run(t.Context(), "sys", "ask")

				e := eventOf(t, *events, "update_plugin")
				assert.Equal(t, domain.KindInvalidParams, domain.KindOf(e.Err), "the model can correct the call")
				assert.Equal(t, "invalid parameters: the plugin acme is not installed", e.Denied)
				results := model.requests[1].Messages[2].Results
				assert.Contains(t, results[0].Content, `"kind":"invalid_params"`)
				assert.Contains(t, results[0].Content, "the plugin acme is not installed")
			})
		}
	}
}

// TestToolsOwnRefusalIsNotRun: a mutating tool that refuses with kind
// denied did nothing either.
func TestToolsOwnRefusalIsNotRun(t *testing.T) {
	mutating := newDescribingTool("Update acme.", nil)
	mutating.err = &domain.ToolError{Kind: domain.KindDenied, Message: "the plugin is pinned"}
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalAuto, OnTool: onTool})

	l.Run(t.Context(), "sys", "ask")

	assert.Equal(t, "the plugin is pinned", eventOf(t, *events, "update_plugin").Denied)
}

// TestFailureOfAMutatingToolIsNotADenial: a tool that ran and failed may have
// changed the site partway, so the event doesn't call it denied.
func TestFailureOfAMutatingToolIsNotADenial(t *testing.T) {
	mutating := newDescribingTool("Update acme.", nil)
	mutating.err = &domain.ToolError{Kind: domain.KindFailed, Message: "the update stopped halfway"}
	onTool, events := recordedEvents()
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "update_plugin")), textResponse("end")}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalAuto, OnTool: onTool})

	l.Run(t.Context(), "sys", "ask")

	e := eventOf(t, *events, "update_plugin")
	assert.Empty(t, e.Denied)
	assert.Equal(t, domain.KindFailed, domain.KindOf(e.Err))
}
