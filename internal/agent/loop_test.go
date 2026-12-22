package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestRunExecutesToolAndReturnsResult(t *testing.T) {
	tool := &fakeTool{name: "list_plugins", result: Result{Content: "3 plugins"}}
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(ToolCall{ID: "c1", Name: "list_plugins", Params: json.RawMessage(`{"a":1}`)}),
		textResponse("done"),
	}}

	out := newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	require.Len(t, model.requests, 2)
	last := model.requests[1].Messages
	msg := last[len(last)-1]
	assert.Equal(t, RoleUser, msg.Role)
	require.Len(t, msg.Results, 1)
	assert.Equal(t, ToolResult{CallID: "c1", Content: "3 plugins"}, msg.Results[0])
	assert.JSONEq(t, `{"a":1}`, string(tool.params[0]))
	assert.False(t, out.Done)
	assert.Equal(t, "done", out.Text)
	assert.Equal(t, 2, out.Iterations)
}

func TestRunStopsWhenToolIsDone(t *testing.T) {
	submit := &fakeTool{name: "submit_report", result: Result{Content: "ok", Done: true}}
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(ToolCall{ID: "c1", Name: "submit_report"}),
	}}

	out := newLoop(t, model, submit).Run(context.Background(), "sys", "audit")

	assert.True(t, out.Done)
	assert.Len(t, model.requests, 1)
	assert.Equal(t, 1, out.Iterations)
}

func TestRunSendsStructuredErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		call string
		want string
	}{
		{
			name: "unknown tool",
			call: "missing",
			want: `{"error":{"kind":"unknown_tool","message":"unknown tool \"missing\""}}`,
		},
		{
			name: "tool error",
			call: "t",
			err:  &domain.ToolError{Kind: domain.KindTimeout, Message: "wp plugin list timed out"},
			want: `{"error":{"kind":"timeout","message":"wp plugin list timed out"}}`,
		},
		{
			name: "plain error",
			call: "t",
			err:  errors.New("boom"),
			want: `{"error":{"kind":"failed","message":"boom"}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &fakeTool{name: "t", err: tt.err}
			model := &scriptedModel{t: t, responses: []Response{
				callResponse(ToolCall{ID: "c1", Name: tt.call}),
				textResponse("ok"),
			}}
			var events []ToolEvent
			l, err := New(Config{Model: model, Tools: []Tool{tool}, OnTool: func(e ToolEvent) { events = append(events, e) }})
			require.NoError(t, err)

			l.Run(context.Background(), "sys", "audit")

			last := model.requests[1].Messages
			res := last[len(last)-1].Results[0]
			assert.True(t, res.IsError)
			assert.Equal(t, tt.want, res.Content)
			require.Len(t, events, 1)
			assert.Error(t, events[0].Err)
		})
	}
}

func TestRunIsAppendOnly(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "x"}}
	provider := map[string]string{"thinking": "opaque"}
	first := callResponse(ToolCall{ID: "c1", Name: "t"})
	first.Message.Provider = provider
	second := callResponse(ToolCall{ID: "c2", Name: "t"})
	model := &scriptedModel{t: t, responses: []Response{first, second, textResponse("end")}}

	newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	require.Len(t, model.requests, 3)
	for i := 1; i < len(model.requests); i++ {
		prev, cur := model.requests[i-1].Messages, model.requests[i].Messages
		require.Greater(t, len(cur), len(prev))
		assert.Equal(t, prev, cur[:len(prev)], "request %d must start with request %d", i, i-1)
	}
	assert.Equal(t, provider, model.requests[1].Messages[1].Provider)
	assert.Len(t, model.requests[0].Messages, 1, "a kept request must not grow later")
}

func TestRunDefaultsEmptyParamsAndSortsToolSpecs(t *testing.T) {
	b := &fakeTool{name: "b"}
	a := &fakeTool{name: "a"}
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(ToolCall{ID: "c1", Name: "b"}),
		textResponse("end"),
	}}

	newLoop(t, model, b, a).Run(context.Background(), "sys", "audit")

	assert.JSONEq(t, `{}`, string(b.params[0]))
	require.Len(t, model.requests[0].Tools, 2)
	assert.Equal(t, "a", model.requests[0].Tools[0].Name)
	assert.Equal(t, "b", model.requests[0].Tools[1].Name)
	assert.Equal(t, "sys", model.requests[0].System)
}

func TestRunGroupsResultsOfOneTurnInCallOrder(t *testing.T) {
	a := &fakeTool{name: "a", result: Result{Content: "A"}}
	b := &fakeTool{name: "b", result: Result{Content: "B"}}
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(ToolCall{ID: "1", Name: "b"}, ToolCall{ID: "2", Name: "a"}),
		textResponse("end"),
	}}

	newLoop(t, model, a, b).Run(context.Background(), "sys", "audit")

	msgs := model.requests[1].Messages
	require.Len(t, msgs, 3)
	assert.Equal(t, []ToolResult{{CallID: "1", Content: "B"}, {CallID: "2", Content: "A"}}, msgs[2].Results)
}

func TestRunAccumulatesUsageAndModels(t *testing.T) {
	tool := &fakeTool{name: "t"}
	r1 := callResponse(ToolCall{ID: "c1", Name: "t"})
	r1.Usage, r1.Model = domain.Usage{Input: 10, Output: 5}, "m1"
	r2 := callResponse(ToolCall{ID: "c2", Name: "t"})
	r2.Usage, r2.Model = domain.Usage{Input: 20, CacheRead: 7}, "m2"
	r3 := textResponse("end")
	r3.Usage, r3.Model = domain.Usage{Output: 1}, "m1"
	model := &scriptedModel{t: t, responses: []Response{r1, r2, r3}}

	out := newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	assert.Equal(t, domain.Usage{Input: 30, Output: 6, CacheRead: 7}, out.Usage)
	assert.Equal(t, []string{"m1", "m2"}, out.Models)
}

func TestNewRejectsDuplicateToolNames(t *testing.T) {
	_, err := New(Config{
		Model: &scriptedModel{t: t},
		Tools: []Tool{&fakeTool{name: "x"}, &fakeTool{name: "x"}},
	})
	assert.ErrorContains(t, err, `duplicate tool "x"`)
}

func TestNewRejectsNilModel(t *testing.T) {
	_, err := New(Config{})
	assert.Error(t, err)
}

func TestRunKeepsTheTextWhenTheFollowUpFails(t *testing.T) {
	tests := []struct {
		name       string
		followUp   func() (Response, error)
		wantReason string
	}{
		{
			name:       "the call fails",
			followUp:   func() (Response, error) { return Response{}, errors.New("overloaded") },
			wantReason: "model error: overloaded",
		},
		{
			name:     "the answer is empty",
			followUp: func() (Response, error) { return textResponse(""), nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := 0
			model := modelFunc(func(context.Context, Request) (Response, error) {
				n++
				if n == 1 {
					return textResponse("my findings"), nil
				}
				return tt.followUp()
			})
			l := newLoopWith(t, Config{Model: model, FinishPrompt: "Please submit."})

			out := l.Run(context.Background(), "sys", "audit")

			assert.Equal(t, "my findings", out.Text)
			assert.Equal(t, tt.wantReason, out.Reason)
			assert.False(t, out.Done)
		})
	}
}

func TestRunDoesNotExecuteAfterCancelDuringConfirmation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	mutating := &fakeTool{name: "flush_cache", perm: domain.PermissionMutating}
	confirmer := confirmerFunc(func(context.Context, Action) (bool, error) {
		cancel()
		return true, nil
	})
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "flush_cache"))}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{mutating}, Approval: domain.ApprovalConfirm, Confirmer: confirmer})

	out := l.Run(ctx, "sys", "audit")

	assert.Empty(t, mutating.params, "an approved action must not run once the run is cancelled")
	assert.Equal(t, "interrupted", out.Reason)
	assert.Len(t, model.requests, 1)
}

func TestRunGivesTheModelACopyOfItsRequest(t *testing.T) {
	tool := &fakeTool{name: "a"}
	var firstTexts, firstTools []string
	n := 0
	model := modelFunc(func(_ context.Context, req Request) (Response, error) {
		n++
		firstTexts = append(firstTexts, req.Messages[0].Text)
		firstTools = append(firstTools, req.Tools[0].Name)
		// Edit what was received, as a careless provider might.
		req.Messages[0].Text = "edited"
		req.Tools[0].Name = "edited"
		if n < 3 {
			return callResponse(call(fmt.Sprint(n), "a")), nil
		}
		return textResponse("end"), nil
	})

	out := newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	assert.Equal(t, []string{"audit", "audit", "audit"}, firstTexts, "the loop's history is not edited")
	assert.Equal(t, []string{"a", "a", "a"}, firstTools, "the loop's tool specs are not edited")
	assert.Equal(t, 3, out.Iterations)
}

// TestModelTurnLog checks what --verbose shows of each model turn: every kind
// of token, so the log explains the cost.
func TestModelTurnLog(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	model := &scriptedModel{t: t, responses: []Response{
		withUsage(textResponse("end"), domain.Usage{Input: 11, Output: 22, CacheRead: 33, CacheWrite: 44}),
	}}
	model.responses[0].Model = "claude-test"

	newLoopWith(t, Config{Model: model, Logger: log}).Run(context.Background(), "sys", "audit")

	assert.Contains(t, buf.String(), `msg="model turn" iteration=1 model=claude-test input_tokens=11 output_tokens=22 cache_read=33 cache_write=44`)
}
