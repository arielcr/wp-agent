package audit

import (
	"context"
	"encoding/json"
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
	hook  func(ctx context.Context)
	calls int
}

func (f *fakeTool) Name() string                  { return f.name }
func (f *fakeTool) Description() string           { return "fake " + f.name }
func (f *fakeTool) Schema() json.RawMessage       { return json.RawMessage(`{"type":"object"}`) }
func (f *fakeTool) Permission() domain.Permission { return domain.PermissionReadOnly }

func (f *fakeTool) Execute(ctx context.Context, _ json.RawMessage) (agent.Result, error) {
	f.calls++
	if f.hook != nil {
		f.hook(ctx)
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
