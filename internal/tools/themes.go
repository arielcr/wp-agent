package tools

import (
	"context"
	"encoding/json"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
)

// listThemes is the list_themes tool.
type listThemes struct{ set *Set }

func (s *Set) listThemes() *listThemes { return &listThemes{set: s} }

func (*listThemes) Name() string { return "list_themes" }

func (*listThemes) Description() string {
	return "List the installed themes with their status, version and available update. " +
		"Updates that can't be installed on this site are reported as blocked. " +
		"Loads the site's code, so updates of commercial themes show up. If that code crashes, " +
		"the list is read again without it. Takes no parameters."
}

func (*listThemes) Schema() json.RawMessage { return emptySchema() }

func (*listThemes) Permission() domain.Permission { return domain.PermissionReadOnly }

// Execute implements agent.Tool. Unlike list_plugins, it never records a code
// load failure: that is list_plugins's finding.
func (t *listThemes) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	l, err := t.set.readExtensions(ctx, "theme")
	if err != nil {
		return agent.Result{}, err
	}
	facts := domain.Facts{
		Themes:  &domain.ThemeFacts{Items: l.extensions(), MayBeBlocked: l.old},
		Notices: l.notices,
	}
	facts.ThemeBlocks, facts.Missing = l.blockFacts(domain.FactThemeBlocks)
	return agent.Result{Content: l.content(), Summary: l.summary(), Facts: facts}, nil
}
