package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

// listPlugins is the list_plugins tool.
type listPlugins struct{ set *Set }

func (s *Set) listPlugins() *listPlugins { return &listPlugins{set: s} }

func (*listPlugins) Name() string { return "list_plugins" }

func (*listPlugins) Description() string {
	return "List the installed plugins with their status, version and available update. " +
		"Updates that can't be installed on this site, for example because they need a newer PHP, are reported as blocked. " +
		"Must-use plugins and drop-ins are listed but not counted as inactive. " +
		"Loads the site's code, so updates of commercial plugins show up. If that code crashes, " +
		"the list is read again without it and the crash is reported. Takes no parameters."
}

func (*listPlugins) Schema() json.RawMessage { return emptySchema() }

func (*listPlugins) Permission() domain.Permission { return domain.PermissionReadOnly }

// Execute implements agent.Tool.
//
// When the site's code crashes and the retry fails too, it returns the first
// error along with a Result that keeps the code load failure.
func (t *listPlugins) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	l, err := t.set.readExtensions(ctx, "plugin")
	if err != nil {
		if l.crash == "" {
			return agent.Result{}, err
		}
		reason := fmt.Sprintf("the plugin list could not be read: %s", err)
		return agent.Result{Facts: domain.Facts{
			CodeLoad: &domain.CodeLoadFacts{FatalError: l.crash},
			Missing: []domain.MissingFact{
				{Kind: domain.FactPlugins, Failed: true, Reason: reason},
				{Kind: domain.FactPluginBlocks, Failed: true, Reason: reason},
			},
		}}, err
	}

	facts := domain.Facts{
		Plugins: &domain.PluginFacts{Items: l.extensions(), MayBeBlocked: l.old},
		Notices: l.notices,
	}
	facts.PluginBlocks, facts.Missing = l.blockFacts(domain.FactPluginBlocks)
	switch {
	case t.set.env.StrictReadOnly:
		facts.Missing = append(facts.Missing, domain.MissingFact{
			Kind: domain.FactCodeLoad, Failed: false, Reason: strictReason + ": site code is not loaded",
		})
	default:
		facts.CodeLoad = &domain.CodeLoadFacts{FatalError: l.crash}
	}
	return agent.Result{Content: l.content(), Summary: l.summary(), Facts: facts}, nil
}
