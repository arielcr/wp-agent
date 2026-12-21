package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// scriptedModel replays canned responses and records every request.
type scriptedModel struct {
	t         *testing.T
	responses []Response
	err       error
	requests  []Request
}

func (m *scriptedModel) Next(_ context.Context, req Request) (Response, error) {
	m.t.Helper()
	m.requests = append(m.requests, req)
	if m.err != nil {
		return Response{}, m.err
	}
	if len(m.requests) > len(m.responses) {
		m.t.Fatalf("model called %d times, only %d responses scripted", len(m.requests), len(m.responses))
	}
	return m.responses[len(m.requests)-1], nil
}

// fakeTool is a Tool with canned behavior that records its calls.
type fakeTool struct {
	name   string
	result Result
	err    error
	params []json.RawMessage
	// perm defaults to read-only.
	perm domain.Permission
	// hook runs inside Execute, before the canned result is returned.
	hook func(ctx context.Context)
}

func (f *fakeTool) Name() string            { return f.name }
func (f *fakeTool) Description() string     { return "fake " + f.name }
func (f *fakeTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeTool) Permission() domain.Permission {
	if f.perm == 0 {
		return domain.PermissionReadOnly
	}
	return f.perm
}

func (f *fakeTool) Execute(ctx context.Context, params json.RawMessage) (Result, error) {
	f.params = append(f.params, params)
	if f.hook != nil {
		f.hook(ctx)
	}
	return f.result, f.err
}

// callResponse is a model response that asks for the given tool calls.
func callResponse(calls ...ToolCall) Response {
	return Response{
		Message: Message{Role: RoleAssistant, Calls: calls},
		Stop:    StopToolUse,
	}
}

// textResponse is a model response that ends the turn with text.
func textResponse(text string) Response {
	return Response{
		Message: Message{Role: RoleAssistant, Text: text},
		Stop:    StopEndTurn,
	}
}

// newLoop builds a Loop with default config around model and tools.
func newLoop(t *testing.T, model Model, tools ...Tool) *Loop {
	t.Helper()
	return newLoopWith(t, Config{Model: model, Tools: tools})
}

// newLoopWith builds a Loop and fails the test when cfg is invalid.
func newLoopWith(t *testing.T, cfg Config) *Loop {
	t.Helper()
	l, err := New(cfg)
	require.NoError(t, err)
	return l
}
