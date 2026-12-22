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

	wp, err := s.wp(ctx)
	if err != nil {
		return agent.Result{}, err
	}
	out, err := s.run(ctx, Command{Argv: wp.Args(false, "core", "check-update")})
	if err != nil {
		return agent.Result{}, err
	}
	// "Up to date" needs clear evidence: an empty list, the blank output of
	// WP-CLI 2.10, or its line that says so. Any other output without JSON,
	// such as a lone PHP warning, is an error, and so is JSON that doesn't
	// parse.
	rows, err := wpcli.Decode[[]coreUpdateRow](out.Stdout)
	if errors.Is(err, wpcli.ErrNoJSON) && saysUpToDate(out.Stdout) {
		rows, err = nil, nil
	}
	if err != nil {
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

// upToDateLine is what WP-CLI prints when core has no update and the output is
// not JSON.
const upToDateLine = "Success: WordPress is at the latest version."

// saysUpToDate reports whether output without JSON says that core is up to
// date: it is blank, or one of its lines is upToDateLine.
func saysUpToDate(stdout string) bool {
	if strings.TrimSpace(stdout) == "" {
		return true
	}
	for line := range strings.Lines(stdout) {
		if strings.TrimSpace(line) == upToDateLine {
			return true
		}
	}
	return false
}
