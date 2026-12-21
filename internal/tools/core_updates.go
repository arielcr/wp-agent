package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// strictReason is the reason a check gives when --strict-read-only turns it off.
const strictReason = "turned off by --strict-read-only"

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
			Facts: domain.Facts{Missing: []domain.MissingFact{
				{Kind: domain.FactCoreUpdates, Failed: false, Reason: strictReason},
			}},
		}, nil
	}

	out, err := s.run(ctx, Command{Argv: s.env.WP.Args(false, "core", "check-update")})
	if err != nil {
		return agent.Result{}, err
	}
	var rows []coreUpdateRow
	// Old WP-CLI prints nothing, not an empty list, when core is up to date.
	if strings.TrimSpace(out.Stdout) != "" {
		if rows, err = wpcli.Decode[[]coreUpdateRow](out.Stdout); err != nil {
			return agent.Result{}, err
		}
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
		Content: fmt.Sprintf("WordPress core: %s available: %s.\n", count(len(rows), "update"), strings.Join(described, ", ")),
		Summary: count(len(rows), "update"),
		Facts:   domain.Facts{CoreUpdates: &facts},
	}, nil
}

// count returns "1 plugin" or "3 plugins".
func count(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
