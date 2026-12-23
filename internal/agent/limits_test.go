package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// modelFunc adapts a function to the Model interface.
type modelFunc func(ctx context.Context, req Request) (Response, error)

func (f modelFunc) Next(ctx context.Context, req Request) (Response, error) { return f(ctx, req) }

// lastResultContent returns the content of the last result in a request.
func lastResultContent(req Request) string {
	msg := req.Messages[len(req.Messages)-1]
	return msg.Results[len(msg.Results)-1].Content
}

func withUsage(r Response, u domain.Usage) Response {
	r.Usage = u
	return r
}

func call(id, name string) ToolCall { return ToolCall{ID: id, Name: name} }

func TestRunWarnsBeforeLimit(t *testing.T) {
	tests := []struct {
		name   string
		limits Limits
		// usage of the first model response.
		usage domain.Usage
		// sleep is how long the tool takes, on the fake clock.
		sleep time.Duration
		// noticeAt is the index of the request whose last message carries the
		// notice, and want are the results of that message.
		noticeAt int
		want     []ToolResult
	}{
		{
			name: "iterations", limits: Limits{MaxIterations: 3}, noticeAt: 2,
			want: []ToolResult{{CallID: "2", Content: "data"}, {CallID: "3", Content: "data\n\n" + LastStepNotice}},
		},
		{
			name: "tokens", limits: Limits{MaxTokens: 100_000}, usage: domain.Usage{Input: 50_000, Output: 40_000}, noticeAt: 1,
			want: []ToolResult{{CallID: "1", Content: "data\n\n" + LastStepNotice}},
		},
		{
			name: "timeout", limits: Limits{Timeout: 100 * time.Second}, sleep: 91 * time.Second, noticeAt: 1,
			want: []ToolResult{{CallID: "1", Content: "data\n\n" + LastStepNotice}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tool := &fakeTool{name: "t", result: Result{Content: "data"}, hook: func(context.Context) { time.Sleep(tt.sleep) }}
				model := &scriptedModel{t: t, responses: []Response{
					withUsage(callResponse(call("1", "t")), tt.usage),
					callResponse(call("2", "t"), call("3", "t")),
					callResponse(call("4", "t")),
				}}
				l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: tt.limits})

				l.Run(context.Background(), "sys", "audit")

				for i := 1; i < tt.noticeAt; i++ {
					assert.NotContains(t, lastResultContent(model.requests[i]), LastStepNotice, "no notice before request %d", tt.noticeAt)
				}
				msgs := model.requests[tt.noticeAt].Messages
				require.Len(t, msgs, 2*tt.noticeAt+1, "the notice is not a separate message")
				assert.Equal(t, tt.want, msgs[len(msgs)-1].Results)
				assert.Empty(t, msgs[len(msgs)-1].Text)
			})
		})
	}
}

func TestRunDoesNotWarnWhenThereIsRoom(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "data"}}
	model := &scriptedModel{t: t, responses: []Response{
		withUsage(callResponse(call("1", "t")), domain.Usage{Input: 89_000}),
		callResponse(call("2", "t")),
		textResponse("end"),
	}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{MaxIterations: 4, MaxTokens: 100_000, Timeout: time.Hour}})

	out := l.Run(context.Background(), "sys", "audit")

	assert.Equal(t, "data", lastResultContent(model.requests[1]))
	assert.Equal(t, "data", lastResultContent(model.requests[2]))
	assert.Empty(t, out.Reason)
}

func TestRunEndsWithTheReasonOfTheLimitAfterTheLastCall(t *testing.T) {
	tests := []struct {
		name   string
		limits Limits
		first  domain.Usage
		sleep  time.Duration
		want   string
	}{
		{name: "iteration limit", limits: Limits{MaxIterations: 2}, want: "iteration limit"},
		{name: "token budget", limits: Limits{MaxTokens: 100_000}, first: domain.Usage{Input: 95_000}, want: "token budget"},
		{name: "timeout", limits: Limits{Timeout: time.Minute}, sleep: 55 * time.Second, want: "timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tool := &fakeTool{name: "t", hook: func(context.Context) { time.Sleep(tt.sleep) }}
				model := &scriptedModel{t: t, responses: []Response{
					withUsage(callResponse(call("1", "t")), tt.first),
					callResponse(call("2", "t")),
				}}
				l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: tt.limits})

				out := l.Run(context.Background(), "sys", "audit")

				assert.Equal(t, tt.want, out.Reason)
				assert.False(t, out.Done)
				assert.Len(t, model.requests, 2, "exactly one more call after the warning")
				assert.Len(t, tool.params, 2, "the last turn's calls still run")
			})
		})
	}
}

// TestRunMakesNoCallOnceTheBudgetIsUsed checks that the token budget is firm:
// once billable usage reaches it, no further call is made, not even one that
// was announced as the last.
func TestRunMakesNoCallOnceTheBudgetIsUsed(t *testing.T) {
	tests := []struct {
		name   string
		limits Limits
		first  Response
	}{
		{
			name: "exactly the budget", limits: Limits{MaxTokens: 100_000},
			first: withUsage(callResponse(call("1", "t")), domain.Usage{Input: 60_000, Output: 40_000}),
		},
		{
			name: "one turn jumps past it", limits: Limits{MaxTokens: 100_000},
			first: withUsage(callResponse(call("1", "t")), domain.Usage{Input: 10, CacheWrite: 150_000, Output: 900}),
		},
		{
			name: "the next call would be the last by iterations", limits: Limits{MaxIterations: 2, MaxTokens: 100_000},
			first: withUsage(callResponse(call("1", "t")), domain.Usage{Input: 120_000}),
		},
		{
			name: "a turn that ends without a call is not asked to finish", limits: Limits{MaxTokens: 100_000},
			first: withUsage(textResponse("first"), domain.Usage{Input: 100_000}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &fakeTool{name: "t", result: Result{Content: "data"}}
			// Only one response: a second call fails the test.
			model := &scriptedModel{t: t, responses: []Response{tt.first}}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: tt.limits, FinishPrompt: "Submit."})

			out := l.Run(context.Background(), "sys", "audit")

			assert.Len(t, model.requests, 1, "no call past the budget")
			assert.Equal(t, "token budget", out.Reason)
			assert.False(t, out.Done)
			assert.Equal(t, 1, out.Iterations)
			assert.Equal(t, tt.first.Usage, out.Usage)
			assert.Len(t, tool.params, len(tt.first.Message.Calls), "the calls of the turn still run")
		})
	}
}

// TestRunCapsOutputAtWhatIsLeft checks that each call may write only what is
// left of the token budget, so the last call can't pass it with its output.
func TestRunCapsOutputAtWhatIsLeft(t *testing.T) {
	turn := domain.Usage{Input: 10, CacheWrite: 8_000, Output: 32_000} // 40,010 billable
	tool := &fakeTool{name: "t", result: Result{Content: "data"}}
	submit := &fakeTool{name: "submit_report", result: Result{Done: true}}
	model := &scriptedModel{t: t, responses: []Response{
		withUsage(callResponse(call("1", "t")), turn),
		withUsage(callResponse(call("2", "t")), turn),
		callResponse(call("3", "submit_report")),
	}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool, submit}, Limits: Limits{MaxTokens: 100_000}})

	out := l.Run(context.Background(), "sys", "audit")

	assert.True(t, out.Done)
	require.Len(t, model.requests, 3)
	var caps []int64
	for _, req := range model.requests {
		caps = append(caps, req.MaxOutputTokens)
	}
	assert.Equal(t, []int64{100_000, 59_990, 19_980}, caps, "the cap shrinks with what is left")
	assert.NotContains(t, lastResultContent(model.requests[2]), LastStepNotice, "80% used: no notice yet")
}

func TestRunWithoutABudgetLeavesTheCapToTheModel(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "data"}}
	model := &scriptedModel{t: t, responses: []Response{
		withUsage(callResponse(call("1", "t")), domain.Usage{Input: 1 << 40}),
		textResponse("end"),
	}}

	newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	require.Len(t, model.requests, 2)
	for _, req := range model.requests {
		assert.Zero(t, req.MaxOutputTokens)
	}
}

// TestRunNeedsRoomForAUsefulAnswer checks the floor of the output cap: with
// less than domain.MinTokenBudget tokens of the budget left, a call couldn't
// even finish a short report, so the run ends instead.
func TestRunNeedsRoomForAUsefulAnswer(t *testing.T) {
	const budget = 100_000
	t.Run("one token less than the floor left", func(t *testing.T) {
		tool := &fakeTool{name: "t", result: Result{Content: "data"}}
		used := domain.Usage{Input: budget - (domain.MinTokenBudget - 1)}
		model := &scriptedModel{t: t, responses: []Response{withUsage(callResponse(call("1", "t")), used)}}
		l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{MaxTokens: budget}})

		out := l.Run(context.Background(), "sys", "audit")

		assert.Len(t, model.requests, 1)
		assert.Equal(t, "token budget", out.Reason)
	})
	t.Run("the floor left", func(t *testing.T) {
		tool := &fakeTool{name: "t", result: Result{Content: "data"}}
		model := &scriptedModel{t: t, responses: []Response{
			withUsage(callResponse(call("1", "t")), domain.Usage{Input: budget - domain.MinTokenBudget}),
			textResponse("end"),
		}}
		l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{MaxTokens: budget}})

		out := l.Run(context.Background(), "sys", "audit")

		require.Len(t, model.requests, 2, "the last call is made")
		assert.Equal(t, int64(domain.MinTokenBudget), model.requests[1].MaxOutputTokens)
		assert.Contains(t, lastResultContent(model.requests[1]), LastStepNotice)
		assert.Equal(t, "token budget", out.Reason)
	})
	t.Run("a budget under the floor makes no call", func(t *testing.T) {
		model := &scriptedModel{t: t}
		l := newLoopWith(t, Config{Model: model, Limits: Limits{MaxTokens: domain.MinTokenBudget - 1}})

		out := l.Run(context.Background(), "sys", "audit")

		assert.Empty(t, model.requests)
		assert.Equal(t, "token budget", out.Reason)
		assert.Zero(t, out.Iterations)
	})
}

func TestRunWithoutLimitsNeverWarns(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "data"}}
	responses := make([]Response, 0, 31)
	for i := range 30 {
		responses = append(responses, withUsage(callResponse(call(fmt.Sprint(i), "t")), domain.Usage{Input: 1 << 40}))
	}
	responses = append(responses, textResponse("end"))
	model := &scriptedModel{t: t, responses: responses}

	out := newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	assert.Equal(t, 31, out.Iterations)
	assert.Empty(t, out.Reason)
	assert.Equal(t, "data", lastResultContent(model.requests[30]))
}

func TestRunEndsAfterOneTurnWithMaxIterationsOne(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "data"}}
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "t"))}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{MaxIterations: 1}})

	out := l.Run(context.Background(), "sys", "audit")

	assert.Equal(t, "iteration limit", out.Reason)
	assert.Len(t, tool.params, 1)
	assert.Equal(t, 1, out.Iterations)
}

func TestRunAsksOnceToFinish(t *testing.T) {
	model := &scriptedModel{t: t, responses: []Response{textResponse("first"), textResponse("second")}}
	l := newLoopWith(t, Config{Model: model, FinishPrompt: "Please submit."})

	out := l.Run(context.Background(), "sys", "audit")

	require.Len(t, model.requests, 2)
	msgs := model.requests[1].Messages
	last := msgs[len(msgs)-1]
	assert.Equal(t, Message{Role: RoleUser, Text: "Please submit."}, last)
	assert.False(t, out.Done)
	assert.Equal(t, "first", out.Text, "the answer, not the reply to the prompt")
	assert.Empty(t, out.Reason)
}

// TestRunKeepsTheAnswerFromBeforeTheFinishPrompt checks which text becomes the
// run's: the model's answer, written before it was asked to submit, and its
// reply to the prompt only when there was no answer.
func TestRunKeepsTheAnswerFromBeforeTheFinishPrompt(t *testing.T) {
	tests := []struct {
		name          string
		answer, reply string
		want          string
	}{
		{"answer and reply", "PHP 7.4 is past its end of life, and the host pins it.", "PHP is old.", "PHP 7.4 is past its end of life, and the host pins it."},
		{"no answer", "", "PHP is old.", "PHP is old."},
		{"no reply", "PHP is old.", "", "PHP is old."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := &scriptedModel{t: t, responses: []Response{textResponse(tt.answer), textResponse(tt.reply)}}
			l := newLoopWith(t, Config{Model: model, FinishPrompt: "Please submit."})

			out := l.Run(context.Background(), "sys", "audit")

			require.Len(t, model.requests, 2)
			assert.Equal(t, tt.want, out.Text)
		})
	}
}

func TestRunWithoutFinishPromptEndsOnText(t *testing.T) {
	model := &scriptedModel{t: t, responses: []Response{textResponse("bye")}}

	out := newLoop(t, model).Run(context.Background(), "sys", "audit")

	assert.Equal(t, "bye", out.Text)
	assert.Empty(t, out.Reason, "the model simply ended its turn")
}

func TestRunSimpleEndIsNotALimitEvenWhenIterationsAreSpent(t *testing.T) {
	model := &scriptedModel{t: t, responses: []Response{textResponse("bye")}}
	l := newLoopWith(t, Config{Model: model, Limits: Limits{MaxIterations: 1}})

	out := l.Run(context.Background(), "sys", "audit")

	assert.Equal(t, "bye", out.Text)
	assert.Empty(t, out.Reason)
}

func TestRunFinishPromptRespectsLimits(t *testing.T) {
	t.Run("no room to ask", func(t *testing.T) {
		model := &scriptedModel{t: t, responses: []Response{textResponse("first")}}
		l := newLoopWith(t, Config{Model: model, FinishPrompt: "Submit.", Limits: Limits{MaxIterations: 1}})

		out := l.Run(context.Background(), "sys", "audit")

		assert.Len(t, model.requests, 1)
		assert.Equal(t, "first", out.Text)
		assert.Equal(t, "iteration limit", out.Reason)
	})
	t.Run("the answer is the last call", func(t *testing.T) {
		model := &scriptedModel{t: t, responses: []Response{textResponse("first"), textResponse("second")}}
		l := newLoopWith(t, Config{Model: model, FinishPrompt: "Submit.", Limits: Limits{MaxIterations: 2}})

		out := l.Run(context.Background(), "sys", "audit")

		assert.Len(t, model.requests, 2)
		assert.Equal(t, "first", out.Text)
		assert.Equal(t, "iteration limit", out.Reason)
	})
	t.Run("the finish prompt is the last call by token budget", func(t *testing.T) {
		model := &scriptedModel{t: t, responses: []Response{
			withUsage(textResponse("first"), domain.Usage{Input: 95_000}),
			textResponse("second"),
		}}
		l := newLoopWith(t, Config{Model: model, FinishPrompt: "Submit.", Limits: Limits{MaxTokens: 100_000}})

		out := l.Run(context.Background(), "sys", "audit")

		require.Len(t, model.requests, 2, "the finish prompt itself is the last call and is still allowed")
		assert.Equal(t, int64(5_000), model.requests[1].MaxOutputTokens)
		assert.Equal(t, "token budget", out.Reason)
	})
}

func TestCacheReadsDontCountTowardsBudget(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "data"}}
	model := &scriptedModel{t: t, responses: []Response{
		withUsage(callResponse(call("1", "t")), domain.Usage{Input: 10_000, CacheRead: 1_000_000}),
		textResponse("end"),
	}}
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{MaxTokens: 100_000}})

	out := l.Run(context.Background(), "sys", "audit")

	require.Len(t, model.requests, 2)
	assert.Equal(t, "data", lastResultContent(model.requests[1]))
	assert.Equal(t, int64(90_000), model.requests[1].MaxOutputTokens, "cache reads don't shrink the cap")
	assert.Empty(t, out.Reason)
}

func TestRunHandlesParallelCallsWithDone(t *testing.T) {
	a := &fakeTool{name: "a"}
	b := &fakeTool{name: "b"}
	submit := &fakeTool{name: "submit", result: Result{Done: true}}
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(call("1", "a"), call("2", "submit"), call("3", "b")),
	}}

	out := newLoop(t, model, a, b, submit).Run(context.Background(), "sys", "audit")

	assert.True(t, out.Done)
	assert.Len(t, a.params, 1)
	assert.Len(t, submit.params, 1)
	assert.Len(t, b.params, 1, "calls after the done one still run")
	assert.Len(t, model.requests, 1)
}

// confirmerFunc adapts a function to the Confirmer interface.
type confirmerFunc func(ctx context.Context, a Action) (bool, error)

func (f confirmerFunc) Confirm(ctx context.Context, a Action) (bool, error) { return f(ctx, a) }

type fakeConfirmer struct {
	answer  bool
	err     error
	actions []Action
}

func (f *fakeConfirmer) Confirm(_ context.Context, a Action) (bool, error) {
	f.actions = append(f.actions, a)
	return f.answer, f.err
}

func TestMutatingTools(t *testing.T) {
	tests := []struct {
		name        string
		approval    domain.Approval
		confirmer   *fakeConfirmer // nil means no Confirmer at all
		wantOffered bool
		wantRuns    bool
		wantKind    domain.ErrorKind
		wantMessage string
		wantAsked   int
	}{
		{name: "read-only hides it", approval: domain.ApprovalReadOnly, wantKind: domain.KindUnknownTool},
		{name: "confirm yes", approval: domain.ApprovalConfirm, confirmer: &fakeConfirmer{answer: true}, wantOffered: true, wantRuns: true, wantAsked: 1},
		{name: "confirm no", approval: domain.ApprovalConfirm, confirmer: &fakeConfirmer{}, wantOffered: true, wantKind: domain.KindDenied, wantMessage: "declined", wantAsked: 1},
		{name: "confirm error", approval: domain.ApprovalConfirm, confirmer: &fakeConfirmer{err: errors.New("no tty")}, wantOffered: true, wantKind: domain.KindDenied, wantMessage: "no tty", wantAsked: 1},
		{name: "confirm without confirmer", approval: domain.ApprovalConfirm, wantOffered: true, wantKind: domain.KindDenied, wantMessage: "no confirmer"},
		{name: "auto", approval: domain.ApprovalAuto, confirmer: &fakeConfirmer{}, wantOffered: true, wantRuns: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mutating := &fakeTool{name: "flush_cache", perm: domain.PermissionMutating, result: Result{Content: "flushed"}}
			readonly := &fakeTool{name: "list_plugins", result: Result{Content: "plugins"}}
			model := &scriptedModel{t: t, responses: []Response{
				callResponse(
					ToolCall{ID: "m", Name: "flush_cache", Params: json.RawMessage(`{"x":1}`)},
					call("r", "list_plugins"),
				),
				textResponse("end"),
			}}
			cfg := Config{Model: model, Tools: []Tool{mutating, readonly}, Approval: tt.approval}
			if tt.confirmer != nil {
				cfg.Confirmer = tt.confirmer
			}
			l := newLoopWith(t, cfg)

			l.Run(context.Background(), "sys", "audit")

			var offered []string
			for _, s := range model.requests[0].Tools {
				offered = append(offered, s.Name)
			}
			if tt.wantOffered {
				assert.Equal(t, []string{"flush_cache", "list_plugins"}, offered)
			} else {
				assert.Equal(t, []string{"list_plugins"}, offered)
			}
			assert.Equal(t, tt.wantRuns, len(mutating.params) == 1)
			assert.Len(t, readonly.params, 1, "read-only tools always run")

			msgs := model.requests[1].Messages
			results := msgs[len(msgs)-1].Results
			require.Len(t, results, 2)
			if tt.wantRuns {
				assert.Equal(t, ToolResult{CallID: "m", Content: "flushed"}, results[0])
			} else {
				assert.True(t, results[0].IsError)
				var payload struct {
					Error struct{ Kind, Message string }
				}
				require.NoError(t, json.Unmarshal([]byte(results[0].Content), &payload))
				assert.Equal(t, string(tt.wantKind), payload.Error.Kind)
				assert.Contains(t, payload.Error.Message, tt.wantMessage)
			}
			if tt.confirmer != nil {
				require.Len(t, tt.confirmer.actions, tt.wantAsked)
				if tt.wantAsked == 1 {
					a := tt.confirmer.actions[0]
					assert.Equal(t, "flush_cache", a.Tool)
					assert.Equal(t, "fake flush_cache", a.Description)
					assert.JSONEq(t, `{"x":1}`, string(a.Params))
				}
			}
		})
	}
}

func TestNewValidatesEveryTool(t *testing.T) {
	invalid := &fakeTool{name: "bad", perm: domain.Permission(99)}
	valid := &fakeTool{name: "ok"}

	_, err := New(Config{Model: &scriptedModel{t: t}, Tools: []Tool{valid, invalid}, Approval: domain.ApprovalReadOnly})
	assert.ErrorContains(t, err, `tool "bad"`)

	zero := &zeroPermissionTool{fakeTool{name: "zero"}}
	_, err = New(Config{Model: &scriptedModel{t: t}, Tools: []Tool{zero}})
	assert.ErrorContains(t, err, `tool "zero"`)

	_, err = New(Config{Model: &scriptedModel{t: t}, Tools: []Tool{valid}, Approval: domain.Approval(7)})
	assert.ErrorContains(t, err, "approval")
}

// zeroPermissionTool reports the invalid zero permission.
type zeroPermissionTool struct{ fakeTool }

func (*zeroPermissionTool) Permission() domain.Permission { return 0 }

func TestConnectionLostEndsRun(t *testing.T) {
	lost := &fakeTool{name: "lost", err: &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh gone"}}
	other := &fakeTool{name: "other"}
	model := &scriptedModel{t: t, responses: []Response{
		withUsage(callResponse(call("1", "lost"), call("2", "other")), domain.Usage{Input: 7}),
	}}

	out := newLoop(t, model, lost, other).Run(context.Background(), "sys", "audit")

	assert.Equal(t, "connection lost", out.Reason)
	assert.False(t, out.Done)
	assert.Len(t, other.params, 1, "every call of the turn runs")
	assert.Equal(t, int64(7), out.Usage.Input)
}

func TestConnectionLostDoesNotBeatDone(t *testing.T) {
	lost := &fakeTool{name: "lost", err: &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh gone"}}
	submit := &fakeTool{name: "submit", result: Result{Done: true}}
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "lost"), call("2", "submit"))}}

	out := newLoop(t, model, lost, submit).Run(context.Background(), "sys", "audit")

	assert.True(t, out.Done)
	assert.Empty(t, out.Reason)
}

func TestToolTimeoutDoesNotEndRun(t *testing.T) {
	slow := &fakeTool{name: "slow", err: &domain.ToolError{Kind: domain.KindTimeout, Message: "too slow"}}
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "slow")), textResponse("end")}}

	out := newLoop(t, model, slow).Run(context.Background(), "sys", "audit")

	assert.Equal(t, "end", out.Text)
	assert.Empty(t, out.Reason)
}

func TestEndingStopsEndRun(t *testing.T) {
	tests := []struct {
		name   string
		stop   StopReason
		detail string
		want   string
	}{
		{name: "refusal", stop: StopRefusal, want: "model refused"},
		{name: "max tokens", stop: StopMaxTokens, want: "output limit"},
		{name: "unusable answer", stop: StopInvalid, want: "unusable model answer"},
		{
			name: "unusable answer with the provider's stop reason", stop: StopInvalid, detail: "schema_enforcement_failed",
			want: "unusable model answer (stop reason schema_enforcement_failed)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &fakeTool{name: "t"}
			resp := callResponse(call("1", "t"))
			resp.Message.Text = "partial"
			resp.Stop = tt.stop
			resp.StopDetail = tt.detail
			resp.Usage = domain.Usage{Input: 3, Output: 4}
			model := &scriptedModel{t: t, responses: []Response{resp}}

			out := newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

			assert.Equal(t, tt.want, out.Reason)
			assert.Empty(t, tool.params, "possibly truncated calls must not run")
			assert.Empty(t, out.Text)
			assert.False(t, out.Done)
			assert.Equal(t, domain.Usage{Input: 3, Output: 4}, out.Usage)
			assert.Equal(t, 1, out.Iterations)
		})
	}
}

// TestRunSaysWhatCutTheAnswer checks the reason of an answer that stopped at
// its output cap. When the loop had shrunk the cap to what was left of the
// token budget, the budget cut it. Otherwise the model adapter's own cap did,
// 32,000 tokens for Claude: the answer was simply too long.
func TestRunSaysWhatCutTheAnswer(t *testing.T) {
	tests := []struct {
		name   string
		budget int64
		// before is the billable usage of the turn before the cut one, if any.
		before int64
		// output is what the cut answer wrote.
		output  int64
		wantCap int64
		want    string
	}{
		{name: "cut at the reduced cap", budget: 100_000, before: 95_000, output: 5_000, wantCap: 5_000, want: "token budget"},
		{name: "cut at the reduced cap of the first call", budget: 20_000, output: 20_000, wantCap: 20_000, want: "token budget"},
		{
			// After a fallback, the output of both attempts counts, and each
			// could write what was left: the budget is spent either way.
			name: "past the reduced cap after a fallback", budget: 100_000, before: 95_000, output: 9_000, wantCap: 5_000,
			want: "token budget",
		},
		{name: "cut at the normal 32,000 cap", budget: 200_000, before: 10_000, output: 32_000, wantCap: 190_000, want: "output limit"},
		{name: "cut at the normal cap without a budget", output: 32_000, want: "output limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := &fakeTool{name: "t", result: Result{Content: "data"}}
			var responses []Response
			if tt.before > 0 {
				responses = append(responses, withUsage(callResponse(call("1", "t")), domain.Usage{Input: tt.before}))
			}
			cut := withUsage(callResponse(call("2", "t")), domain.Usage{Output: tt.output})
			cut.Message.Text = "partial"
			cut.Stop = StopMaxTokens
			responses = append(responses, cut)
			model := &scriptedModel{t: t, responses: responses}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{MaxTokens: tt.budget}})

			out := l.Run(context.Background(), "sys", "audit")

			require.Len(t, model.requests, len(responses))
			assert.Equal(t, tt.wantCap, model.requests[len(responses)-1].MaxOutputTokens)
			assert.Equal(t, tt.want, out.Reason)
			assert.Len(t, tool.params, len(responses)-1, "the cut answer's calls must not run")
			assert.False(t, out.Done)
		})
	}
}

func TestModelErrorEndsRun(t *testing.T) {
	tool := &fakeTool{name: "t"}
	n := 0
	model := modelFunc(func(context.Context, Request) (Response, error) {
		n++
		if n == 1 {
			return withUsage(callResponse(call("1", "t")), domain.Usage{Output: 9}), nil
		}
		return Response{}, errors.New("overloaded")
	})

	out := newLoop(t, model, tool).Run(context.Background(), "sys", "audit")

	assert.Equal(t, "model error: overloaded", out.Reason)
	assert.Equal(t, int64(9), out.Usage.Output, "usage so far is kept")
	assert.Equal(t, 1, out.Iterations)
}

func TestCancelEndsRun(t *testing.T) {
	t.Run("cancelled before the next model call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		tool := &fakeTool{name: "t", hook: func(context.Context) { cancel() }}
		model := &scriptedModel{t: t, responses: []Response{
			withUsage(callResponse(call("1", "t")), domain.Usage{Input: 5}),
		}}

		out := newLoop(t, model, tool).Run(ctx, "sys", "audit")

		assert.Equal(t, "interrupted", out.Reason)
		assert.Len(t, model.requests, 1)
		assert.Equal(t, int64(5), out.Usage.Input)
	})
	t.Run("cancelled between calls of a turn", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		first := &fakeTool{name: "first", hook: func(context.Context) { cancel() }}
		var secondCtxErr error
		second := &fakeTool{name: "second", hook: func(ctx context.Context) { secondCtxErr = ctx.Err() }}
		model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "first"), call("2", "second"))}}

		out := newLoop(t, model, first, second).Run(ctx, "sys", "audit")

		assert.Equal(t, "interrupted", out.Reason)
		assert.Len(t, second.params, 1, "the rest of the turn still runs")
		assert.ErrorIs(t, secondCtxErr, context.Canceled, "with the ended context, so a site tool fails fast")
	})
	t.Run("cancelled before starting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		model := &scriptedModel{t: t}

		out := newLoop(t, model).Run(ctx, "sys", "audit")

		assert.Equal(t, "interrupted", out.Reason)
		assert.Empty(t, model.requests)
	})
	t.Run("done that already arrived still counts", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		submit := &fakeTool{name: "submit", result: Result{Done: true}, hook: func(context.Context) { cancel() }}
		model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "submit"))}}

		out := newLoop(t, model, submit).Run(ctx, "sys", "audit")

		assert.True(t, out.Done)
		assert.Empty(t, out.Reason)
	})
	t.Run("model error caused by the context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		model := modelFunc(func(ctx context.Context, _ Request) (Response, error) {
			cancel()
			return Response{}, fmt.Errorf("request failed: %w", ctx.Err())
		})

		out := newLoop(t, model).Run(ctx, "sys", "audit")

		assert.Equal(t, "interrupted", out.Reason)
	})
}

func TestDeadlineEndsRunWithTimeout(t *testing.T) {
	t.Run("limit timeout is a hard deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			model := modelFunc(func(ctx context.Context, _ Request) (Response, error) {
				<-ctx.Done()
				return Response{}, ctx.Err()
			})
			l := newLoopWith(t, Config{Model: model, Limits: Limits{Timeout: time.Minute}})

			out := l.Run(context.Background(), "sys", "audit")

			assert.Equal(t, "timeout", out.Reason)
		})
	})
	t.Run("caller deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			tool := &fakeTool{name: "t", hook: func(context.Context) { time.Sleep(2 * time.Minute) }}
			model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "t"))}}

			out := newLoop(t, model, tool).Run(ctx, "sys", "audit")

			assert.Equal(t, "timeout", out.Reason)
			assert.Len(t, model.requests, 1)
		})
	})
}

// honorsContext is a tool hook that works for d, or until its context is done.
func honorsContext(d time.Duration) func(context.Context) {
	return func(ctx context.Context) {
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	}
}

func TestToolsLeaveRoomForTheLastTurn(t *testing.T) {
	t.Run("five slow calls in one turn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			tool := &fakeTool{name: "t", result: Result{Content: "data"}, hook: honorsContext(25 * time.Second)}
			submit := &fakeTool{name: "submit", result: Result{Done: true}}
			model := &scriptedModel{t: t, responses: []Response{
				callResponse(call("1", "t"), call("2", "t"), call("3", "t"), call("4", "t"), call("5", "t")),
				callResponse(call("6", "submit")),
			}}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool, submit}, Limits: Limits{Timeout: 100 * time.Second}})

			out := l.Run(context.Background(), "sys", "audit")

			assert.True(t, out.Done)
			assert.Empty(t, out.Reason)
			require.Len(t, model.requests, 2)
			assert.Contains(t, lastResultContent(model.requests[1]), LastStepNotice)
		})
	})
	t.Run("a slow call before the submission", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			slow := &fakeTool{name: "slow", hook: func(ctx context.Context) { <-ctx.Done() }}
			submit := &fakeTool{name: "submit", result: Result{Done: true}}
			model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "slow"), call("2", "submit"))}}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{slow, submit}, Limits: Limits{Timeout: 100 * time.Second}})

			out := l.Run(context.Background(), "sys", "audit")

			assert.True(t, out.Done)
			assert.Len(t, submit.params, 1)
		})
	})
	t.Run("the last turn gets the whole deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var deadlines []time.Duration
			start := time.Now()
			tool := &fakeTool{name: "t", hook: func(ctx context.Context) {
				d, _ := ctx.Deadline()
				deadlines = append(deadlines, d.Sub(start))
				time.Sleep(95 * time.Second)
			}}
			model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "t")), callResponse(call("2", "t"))}}
			l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{Timeout: 100 * time.Second}})

			out := l.Run(context.Background(), "sys", "audit")

			assert.Equal(t, []time.Duration{90 * time.Second, 100 * time.Second}, deadlines)
			assert.Equal(t, "timeout", out.Reason)
		})
	})
}

// TestReportInTheTurnThatRanOutOfTime checks that a deadline that passes during
// a slow call doesn't lose the report later in the same turn. The rest of the
// turn runs with the ended context: a tool that honors it fails at once, and
// submit_report, which ignores it, still ends the run.
func TestReportInTheTurnThatRanOutOfTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		slow := &fakeTool{name: "slow", result: Result{Content: "done late"}, hook: func(context.Context) { time.Sleep(2 * time.Minute) }}
		site := &fakeTool{name: "site", err: &domain.ToolError{Kind: domain.KindTimeout, Message: "stopped: the audit ran out of time"}}
		var siteCtxErr error
		site.hook = func(ctx context.Context) { siteCtxErr = ctx.Err() }
		submit := &fakeTool{name: "submit_report", result: Result{Done: true}}
		model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "slow"), call("2", "site"), call("3", "submit_report"))}}
		var events []ToolEvent
		l := newLoopWith(t, Config{Model: model, Tools: []Tool{slow, site, submit}, OnTool: func(e ToolEvent) { events = append(events, e) }})

		out := l.Run(ctx, "sys", "audit")

		assert.True(t, out.Done, "the report counts")
		assert.Empty(t, out.Reason)
		assert.Len(t, submit.params, 1)
		assert.Len(t, site.params, 1)
		assert.ErrorIs(t, siteCtxErr, context.DeadlineExceeded)
		assert.Len(t, events, 3, "every call of the turn got a result")
	})
}

func TestTimeoutReserveBoundaryIsInclusive(t *testing.T) {
	tests := []struct {
		name       string
		sleep      time.Duration
		wantNotice bool
	}{
		{name: "11 percent remains", sleep: 89 * time.Second},
		{name: "exactly 10 percent remains", sleep: 90 * time.Second, wantNotice: true},
		{name: "9 percent remains", sleep: 91 * time.Second, wantNotice: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tool := &fakeTool{name: "t", result: Result{Content: "data"}, hook: func(context.Context) { time.Sleep(tt.sleep) }}
				model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "t")), textResponse("end")}}
				l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, Limits: Limits{Timeout: 100 * time.Second}})

				l.Run(context.Background(), "sys", "audit")

				got := lastResultContent(model.requests[1])
				if tt.wantNotice {
					assert.Equal(t, "data\n\n"+LastStepNotice, got)
				} else {
					assert.Equal(t, "data", got)
				}
			})
		})
	}
}

func TestNewRejectsNegativeLimits(t *testing.T) {
	tests := []struct {
		name   string
		limits Limits
		want   string
	}{
		{name: "iterations", limits: Limits{MaxIterations: -1}, want: "MaxIterations"},
		{name: "tokens", limits: Limits{MaxTokens: -1}, want: "MaxTokens"},
		{name: "timeout", limits: Limits{Timeout: -time.Second}, want: "Timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(Config{Model: &scriptedModel{t: t}, Limits: tt.limits})
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestRunReportsAFullToolEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boom := errors.New("boom")
		tool := &fakeTool{
			name: "t", result: Result{Summary: "3 plugins"}, err: boom,
			hook: func(context.Context) { time.Sleep(3 * time.Second) },
		}
		model := &scriptedModel{t: t, responses: []Response{
			callResponse(call("1", "t")),
			callResponse(ToolCall{ID: "2", Name: "t", Params: json.RawMessage(`{"a":1}`)}),
			textResponse("end"),
		}}
		var events []ToolEvent
		l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, OnTool: func(e ToolEvent) { events = append(events, e) }})

		l.Run(context.Background(), "sys", "audit")

		assert.Equal(t, []ToolEvent{
			{Iteration: 1, Name: "t", Params: json.RawMessage(`{}`), Summary: "3 plugins", Err: boom, Duration: 3 * time.Second},
			{Iteration: 2, Name: "t", Params: json.RawMessage(`{"a":1}`), Summary: "3 plugins", Err: boom, Duration: 3 * time.Second},
		}, events)
	})
}

func TestRunPassesTheWarningOn(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Summary: "503", Warn: true}}
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "t")), textResponse("end")}}
	var events []ToolEvent
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, OnTool: func(e ToolEvent) { events = append(events, e) }})

	l.Run(context.Background(), "sys", "audit")

	require.Len(t, events, 1)
	assert.True(t, events[0].Warn)
}

func TestRunPassesNotRunOn(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Summary: "turned off", NotRun: true}}
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "t")), textResponse("end")}}
	var events []ToolEvent
	l := newLoopWith(t, Config{Model: model, Tools: []Tool{tool}, OnTool: func(e ToolEvent) { events = append(events, e) }})

	l.Run(context.Background(), "sys", "audit")

	require.Len(t, events, 1)
	assert.True(t, events[0].NotRun)
}

func TestRunDoesNotEndWhenADoneToolFails(t *testing.T) {
	submit := &fakeTool{name: "submit", result: Result{Done: true}, err: errors.New("invalid report")}
	model := &scriptedModel{t: t, responses: []Response{callResponse(call("1", "submit")), textResponse("end")}}

	out := newLoop(t, model, submit).Run(context.Background(), "sys", "audit")

	assert.False(t, out.Done, "a failed submission does not finish the run")
	assert.Len(t, model.requests, 2)
	assert.True(t, model.requests[1].Messages[2].Results[0].IsError)
	assert.Equal(t, "end", out.Text)
}
