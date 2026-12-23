package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

var testNow = time.Date(2026, time.December, 21, 18, 40, 0, 0, time.UTC)

func clock() time.Time { return testNow }

// fakeTool is a tool with a canned result. It counts its calls.
type fakeTool struct {
	name   string
	result agent.Result
	err    error
	// hook runs inside Execute, before the result is returned.
	hook func(ctx context.Context)
	// later, when set, gives the result of every call after the first.
	later  func() (agent.Result, error)
	calls  int
	params []json.RawMessage
}

func (f *fakeTool) Name() string                  { return f.name }
func (f *fakeTool) Description() string           { return "fake " + f.name }
func (f *fakeTool) Schema() json.RawMessage       { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeTool) Permission() domain.Permission { return domain.PermissionReadOnly }

func (f *fakeTool) Execute(ctx context.Context, params json.RawMessage) (agent.Result, error) {
	f.calls++
	f.params = append(f.params, params)
	if f.hook != nil {
		f.hook(ctx)
	}
	if f.later != nil && f.calls > 1 {
		return f.later()
	}
	return f.result, f.err
}

// describingTool is a fakeTool that also has the optional Describe method.
type describingTool struct {
	fakeTool
	text string
	err  error
}

func (d *describingTool) Describe(context.Context, json.RawMessage) (string, error) {
	return d.text, d.err
}

// changingTool is a describingTool that can change the site.
type changingTool struct{ describingTool }

func (*changingTool) Permission() domain.Permission { return domain.PermissionMutating }

// newChangingTool returns a mutating fake named update_plugin whose Describe
// gives text.
func newChangingTool(text string) *changingTool {
	return &changingTool{describingTool{
		fakeTool: fakeTool{name: "update_plugin", result: agent.Result{Content: "Updated.", Summary: "acme 1.3.0 is installed"}},
		text:     text,
	}}
}

// fakeConfirmer answers with the answers in order, and records what it was
// asked. It answers no once they run out.
type fakeConfirmer struct {
	answers []bool
	err     error
	asked   []agent.Action
}

func (f *fakeConfirmer) Confirm(_ context.Context, a agent.Action) (bool, error) {
	f.asked = append(f.asked, a)
	if f.err != nil {
		return false, f.err
	}
	if len(f.asked) > len(f.answers) {
		return false, nil
	}
	return f.answers[len(f.asked)-1], nil
}

// goodBaseline returns fakes with the names of the real baseline tools, each
// giving all its facts.
func goodBaseline() []*fakeTool {
	return []*fakeTool{
		{name: "site_info", result: agent.Result{Summary: "WordPress 7.2", Facts: domain.Facts{Site: &domain.SiteFacts{PHPVersion: "8.4.1"}}}},
		{name: "check_core_updates", result: agent.Result{Facts: domain.Facts{CoreUpdates: &domain.CoreUpdateFacts{}}}},
		{name: "list_plugins", result: agent.Result{Facts: domain.Facts{
			Plugins: &domain.PluginFacts{}, PluginBlocks: &domain.UpdateBlockFacts{}, CodeLoad: &domain.CodeLoadFacts{},
		}}},
		{name: "list_themes", result: agent.Result{Facts: domain.Facts{Themes: &domain.ThemeFacts{}, ThemeBlocks: &domain.UpdateBlockFacts{}}}},
		{name: "db_overview", result: agent.Result{Facts: domain.Facts{Tables: &domain.TableFacts{}, Options: &domain.OptionFacts{}}}},
		{name: "list_cron_events", result: agent.Result{Facts: domain.Facts{Cron: &domain.CronFacts{}}}},
		{name: "read_error_log", result: agent.Result{Facts: domain.Facts{ErrorLog: &domain.ErrorLogFacts{}}}},
		{name: "http_check", result: agent.Result{Facts: domain.Facts{
			HomeResponse: &domain.HomeResponseFacts{Status: 200}, HomePage: &domain.HomePageFacts{},
		}}},
	}
}

func asTools(fakes []*fakeTool) []agent.Tool {
	out := make([]agent.Tool, len(fakes))
	for i, f := range fakes {
		out[i] = f
	}
	return out
}

// scriptedModel replays canned responses and records every request. A nil
// response stands for a failed call, with err.
type scriptedModel struct {
	t         *testing.T
	responses []*agent.Response
	err       error
	requests  []agent.Request
	// deadlines are the deadlines of the contexts of the calls.
	deadlines []time.Time
	// onNext, when set, runs at the start of every call.
	onNext func()
}

func (m *scriptedModel) Next(ctx context.Context, req agent.Request) (agent.Response, error) {
	m.t.Helper()
	if m.onNext != nil {
		m.onNext()
	}
	m.requests = append(m.requests, req)
	deadline, _ := ctx.Deadline()
	m.deadlines = append(m.deadlines, deadline)
	if len(m.requests) > len(m.responses) {
		m.t.Fatalf("model called %d times, only %d responses scripted", len(m.requests), len(m.responses))
	}
	resp := m.responses[len(m.requests)-1]
	if resp == nil {
		return agent.Response{}, m.err
	}
	return *resp, nil
}

// firstResults returns the tool results that answer the calls of the model's
// first turn: the second request sends them.
func (m *scriptedModel) firstResults() []agent.ToolResult {
	m.t.Helper()
	if len(m.requests) < 2 {
		m.t.Fatalf("the model was called %d times, so no request sent the results of its first turn", len(m.requests))
	}
	msgs := m.requests[1].Messages
	return msgs[len(msgs)-1].Results
}

// script returns a model that answers with the responses in order.
func script(t *testing.T, responses ...*agent.Response) *scriptedModel {
	return &scriptedModel{t: t, responses: responses}
}

// calls is a model turn that calls tools. Each call is a name and its
// parameters as JSON.
func calls(nameParams ...string) *agent.Response {
	msg := agent.Message{Role: agent.RoleAssistant}
	for i := 0; i+1 < len(nameParams); i += 2 {
		msg.Calls = append(msg.Calls, agent.ToolCall{
			ID: fmt.Sprintf("call-%d", i/2+1), Name: nameParams[i], Params: json.RawMessage(nameParams[i+1]),
		})
	}
	return &agent.Response{Message: msg, Stop: agent.StopToolUse, Model: "claude-test", Usage: domain.Usage{Input: 1000, Output: 100}}
}

// says is a model turn that ends with text and no call.
func says(text string) *agent.Response {
	return &agent.Response{Message: agent.Message{Role: agent.RoleAssistant, Text: text}, Stop: agent.StopEndTurn, Model: "claude-test"}
}

// submit is a model turn that calls submit_report with these parameters.
func submit(params string) *agent.Response { return calls("submit_report", params) }

// validReport is a submission that every audit with the php-end-of-life
// finding accepts.
const validReport = `{"summary":"PHP is old.","explanations":[{"finding_id":"php-end-of-life","cause":"The host pins PHP 7.4.","recommendation":"Ask the host for PHP 8.4."}],"observations":[]}`

// oldPHPBaseline is goodBaseline with a PHP version that is past its end of
// life, so the audit has the php-end-of-life finding.
func oldPHPBaseline() []*fakeTool {
	fakes := goodBaseline()
	fakes[0].result.Facts.Site = &domain.SiteFacts{PHPVersion: "7.4.33"}
	return fakes
}
