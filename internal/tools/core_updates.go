package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// coreUpdates is the check_core_updates tool.
type coreUpdates struct{ set *Set }

func (s *Set) coreUpdates() *coreUpdates { return &coreUpdates{set: s} }

func (*coreUpdates) Name() string { return "check_core_updates" }

func (*coreUpdates) Description() string {
	return "List the WordPress core updates that are available, each marked minor or major. Takes no parameters."
}

func (*coreUpdates) Schema() json.RawMessage { return emptySchema() }

func (*coreUpdates) Permission() domain.Permission { return domain.PermissionReadOnly }

// coreUpdateRow is a row of "wp core check-update".
type coreUpdateRow struct {
	Version    string `json:"version"`
	UpdateType string `json:"update_type"`
}

// Execute implements agent.Tool.
func (t *coreUpdates) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	s := t.set
	if s.env.StrictReadOnly {
		// WP-CLI can't run this check without refreshing WordPress's cached
		// update data.
		return agent.Result{
			Content: "The core update check was not run: --strict-read-only turns it off, " +
				"because WP-CLI can't run it without refreshing the update data that WordPress caches.\n",
			Summary: strictReason,
			NotRun:  true,
			Facts: domain.Facts{Missing: []domain.MissingFact{
				{Kind: domain.FactCoreUpdates, Failed: false, Reason: strictReason},
			}},
		}, nil
	}

	out, err := s.run(ctx, Command{Argv: s.env.WP.Args(false, "core", "check-update")})
	if err != nil {
		return agent.Result{}, err
	}
	// Old WP-CLI prints nothing, not an empty list, when core is up to date,
	// and what the account prints on login can come before that nothing. So
	// output without any JSON means no updates. JSON that doesn't parse is
	// an error, never "up to date".
	rows, err := wpcli.Decode[[]coreUpdateRow](out.Stdout)
	if err != nil && !errors.Is(err, wpcli.ErrNoJSON) {
		return agent.Result{}, err
	}

	var facts domain.CoreUpdateFacts
	var described []string
	for _, r := range rows {
		facts.Updates = append(facts.Updates, domain.CoreUpdate{Version: r.Version, Type: r.UpdateType})
		described = append(described, fmt.Sprintf("%s (%s)", r.Version, r.UpdateType))
	}
	if len(rows) == 0 {
		return agent.Result{
			Content: "WordPress core is up to date.\n",
			Summary: "up to date",
			Facts:   domain.Facts{CoreUpdates: &facts},
		}, nil
	}
	return agent.Result{
		Content: fmt.Sprintf("WordPress core: %s available: %s.\n", format.Count(len(rows), "update"), strings.Join(described, ", ")),
		Summary: format.Count(len(rows), "update"),
		Facts:   domain.Facts{CoreUpdates: &facts},
	}, nil
}
