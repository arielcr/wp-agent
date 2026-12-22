package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// cronTimeLayout is how "wp cron event list" prints next_run_gmt.
const cronTimeLayout = "2006-01-02 15:04:05"

// listCronEvents is the list_cron_events tool.
type listCronEvents struct{ set *Set }

func (s *Set) listCronEvents() *listCronEvents { return &listCronEvents{set: s} }

func (*listCronEvents) Name() string { return "list_cron_events" }

func (*listCronEvents) Description() string {
	return "List the scheduled WP-Cron events, grouped by hook: how many events each hook has, " +
		"when the next one runs (UTC) and how often it repeats. Event arguments are not shown. Takes no parameters."
}

func (*listCronEvents) Schema() json.RawMessage { return emptySchema() }

func (*listCronEvents) Permission() domain.Permission { return domain.PermissionReadOnly }

// cronRow is a row of "wp cron event list". The arguments of an event can hold
// personal data, so the command never asks for them.
type cronRow struct {
	Hook       string      `json:"hook"`
	NextRunGMT looseString `json:"next_run_gmt"`
	Recurrence looseString `json:"recurrence"`
}

// Execute implements agent.Tool.
func (t *listCronEvents) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	s := t.set
	wp, err := s.wp(ctx)
	if err != nil {
		return agent.Result{}, err
	}
	out, err := s.run(ctx, Command{Argv: wp.Args(false, "cron", "event", "list", "--fields=hook,next_run_gmt,recurrence")})
	if err != nil {
		return agent.Result{}, err
	}
	// With nothing scheduled, WP-CLI 2.10, 2.12 and 3.0 all print [], not
	// nothing: list_() turns the "no_events" error into an empty list and
	// hands it to the JSON formatter. So output without JSON, a login banner
	// alone included, means the command didn't work, and the check fails.
	rows, err := wpcli.Decode[[]cronRow](out.Stdout)
	if err != nil {
		return agent.Result{}, err
	}

	facts := &domain.CronFacts{}
	for _, r := range rows {
		// A time that can't be read is the zero time: the event stays.
		next, _ := time.ParseInLocation(cronTimeLayout, string(r.NextRunGMT), time.UTC)
		facts.Events = append(facts.Events, domain.CronEvent{Hook: r.Hook, NextRun: next, Recurrence: string(r.Recurrence)})
	}
	slices.SortStableFunc(facts.Events, func(a, b domain.CronEvent) int {
		// Unreadable times (the zero time) go last.
		return cmp.Or(
			cmp.Compare(boolInt(a.NextRun.IsZero()), boolInt(b.NextRun.IsZero())),
			a.NextRun.Compare(b.NextRun),
			strings.Compare(a.Hook, b.Hook),
			strings.Compare(a.Recurrence, b.Recurrence))
	})

	content, hooks := cronContent(facts.Events)
	return agent.Result{
		Content: content,
		Summary: format.Count(len(facts.Events), "event") + ", " + format.Count(hooks, "hook"),
		Facts:   domain.Facts{Cron: facts},
	}, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// cronContent returns the totals and one line per hook, and the number of
// hooks. Events are sorted, so a hook's first readable time is its next run.
func cronContent(events []domain.CronEvent) (string, int) {
	type group struct {
		n           int
		next        time.Time
		recurrences []string
	}
	var order []string
	groups := map[string]*group{}
	for _, e := range events {
		g, ok := groups[e.Hook]
		if !ok {
			g = &group{}
			groups[e.Hook] = g
			order = append(order, e.Hook)
		}
		g.n++
		if g.next.IsZero() {
			g.next = e.NextRun
		}
		if e.Recurrence != "" && !slices.Contains(g.recurrences, e.Recurrence) {
			g.recurrences = append(g.recurrences, e.Recurrence)
		}
	}

	lines := make([]string, len(order))
	for i, hook := range order {
		g := groups[hook]
		next := "next time unknown"
		if !g.next.IsZero() {
			next = "next " + g.next.Format(cronTimeLayout)
		}
		line := fmt.Sprintf("- %s: %s, %s", hook, format.Count(g.n, "event"), next)
		if len(g.recurrences) > 0 {
			line += ", recurrence " + strings.Join(g.recurrences, ", ")
		}
		lines[i] = line
	}
	head := fmt.Sprintf("%s, %s. Times are UTC.", format.Count(len(events), "event"), format.Count(len(order), "hook"))
	if len(lines) == 0 {
		return head + "\n", 0
	}
	return head + "\n" + sanitize.Limit(lines, maxListBytes), len(order)
}
