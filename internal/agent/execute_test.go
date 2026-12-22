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

// panicTool is a Tool whose Execute panics with value.
type panicTool struct {
	fakeTool
	value any
}

func (p *panicTool) Execute(context.Context, json.RawMessage) (Result, error) {
	if p.value == nil {
		writeNilMap(nil) // a runtime error
	}
	panic(p.value)
}

// writeNilMap writes to the nil map it is given, which panics.
func writeNilMap(m map[string]int) { m["x"] = 1 }

func TestExecutePanic(t *testing.T) {
	tests := []struct {
		name  string
		value any
	}{
		{"string value", "boom"},
		{"error value", errors.New("boom")},
		{"runtime error", nil},
	}
	const wantMsg = `internal error in tool "p", please report it as a bug`
	for _, tt := range tests {
		for _, withLog := range []bool{true, false} {
			name := tt.name + " with nil logger"
			var log *slog.Logger
			var buf bytes.Buffer
			if withLog {
				name = tt.name + " with logger"
				log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			}
			t.Run(name, func(t *testing.T) {
				tool := &panicTool{fakeTool: fakeTool{name: "p"}, value: tt.value}

				res, err := Execute(context.Background(), log, tool, json.RawMessage(`{}`))

				assert.Equal(t, Result{}, res)
				var te *domain.ToolError
				require.ErrorAs(t, err, &te)
				assert.Equal(t, domain.KindFailed, te.Kind)
				assert.Equal(t, wantMsg, te.Message)
				assert.Equal(t, wantMsg, err.Error())
				assert.True(t, Panicked(err))
				assert.True(t, Panicked(fmt.Errorf("wrapped: %w", err)), "a wrapped panic is still one")
				if withLog {
					assert.Contains(t, buf.String(), "panicTool")
					assert.Contains(t, buf.String(), "panic_type=")
					assert.NotContains(t, buf.String(), "boom")
				}
			})
		}
	}
}

func TestExecutePassesThroughResults(t *testing.T) {
	tool := &fakeTool{name: "t", result: Result{Content: "ok"}}
	res, err := Execute(context.Background(), nil, tool, json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "ok", res.Content)

	want := errors.New("plain")
	_, err = Execute(context.Background(), nil, &fakeTool{name: "t", err: want}, nil)
	assert.Same(t, want, err)
	assert.False(t, Panicked(err))
	assert.False(t, Panicked(&domain.ToolError{Kind: domain.KindFailed, Message: "a plain failure"}))
	assert.False(t, Panicked(nil))
}

func TestRunContinuesAfterToolPanic(t *testing.T) {
	bad := &panicTool{fakeTool: fakeTool{name: "bad"}, value: "secret-value in site data"}
	good := &fakeTool{name: "good", result: Result{Content: "fine"}}
	submit := &fakeTool{name: "submit", result: Result{Content: "ok", Done: true}}
	model := &scriptedModel{t: t, responses: []Response{
		callResponse(ToolCall{ID: "c1", Name: "bad"}, ToolCall{ID: "c2", Name: "good"}),
		callResponse(ToolCall{ID: "c3", Name: "submit"}),
	}}
	var buf bytes.Buffer
	var events []ToolEvent
	l := newLoopWith(t, Config{
		Model: model, Tools: []Tool{bad, good, submit},
		Logger: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		OnTool: func(e ToolEvent) { events = append(events, e) },
	})

	out := l.Run(context.Background(), "sys", "audit")

	assert.True(t, out.Done)
	require.Len(t, model.requests, 2)
	msgs := model.requests[1].Messages
	results := msgs[len(msgs)-1].Results
	require.Len(t, results, 2)
	assert.Equal(t, "c1", results[0].CallID)
	assert.True(t, results[0].IsError)
	assert.JSONEq(t, `{"error":{"kind":"failed","message":"internal error in tool \"bad\", please report it as a bug"}}`, results[0].Content)
	assert.Equal(t, ToolResult{CallID: "c2", Content: "fine"}, results[1])
	assert.Len(t, good.params, 1, "the later call of the turn still ran")

	for _, m := range msgs {
		assert.NotContains(t, m.Text, "secret-value")
		for _, r := range m.Results {
			assert.NotContains(t, r.Content, "secret-value")
		}
	}
	require.NotEmpty(t, events)
	require.Error(t, events[0].Err)
	assert.NotContains(t, events[0].Err.Error(), "secret-value")
	assert.Equal(t, domain.KindFailed, domain.KindOf(events[0].Err))

	logged := buf.String()
	assert.NotContains(t, logged, "secret-value", "the panic value can hold site data")
	assert.Contains(t, logged, "panic_type=string")
	assert.Contains(t, logged, "panicTool).Execute", "the stack trace names the tool")
}
