package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const (
	// updateCheckTimeout is longer than the default because the update check
	// calls WordPress.org.
	updateCheckTimeout = 60 * time.Second
	// minBlockedUpdateVersion is the first WP-CLI that can tell a blocked
	// update from an installable one.
	minBlockedUpdateVersion = "2.12"
	// maxListBytes caps the lines of a plugin or theme list in a tool's content.
	maxListBytes = 8000

	blockedReason = "WP-CLI version too old"
	staleNotice   = "Update data may be stale: --strict-read-only skips the update check."
)

// updateState is the "update" column of "wp plugin list" and "wp theme list":
// "available", "unavailable", "none" or, for must-use plugins and drop-ins,
// the boolean false, which reads as "".
type updateState string

// UnmarshalJSON implements json.Unmarshaler.
func (u *updateState) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) != nil {
		s = ""
	}
	*u = updateState(s)
	return nil
}

// extensionRow is a row of "wp plugin list" or "wp theme list" with WP-CLI's
// default columns. WP-CLI 2.12 and later add requires and requires_php by
// themselves when an update is blocked.
type extensionRow struct {
	Name          string      `json:"name"`
	Status        string      `json:"status"`
	Version       string      `json:"version"`
	Update        updateState `json:"update"`
	UpdateVersion string      `json:"update_version"`
	Requires      string      `json:"requires"`
	RequiresPHP   string      `json:"requires_php"`
}

// listedExtension is one row, ready for facts and content.
type listedExtension struct {
	domain.Extension
	// newVersion is the version of the update as WP-CLI printed it. It is
	// kept for the content: a blocked update has no UpdateVersion in the facts.
	newVersion string
	hasUpdate  bool
	block      *domain.UpdateBlock
}

// extensionList is what list_plugins and list_themes read.
type extensionList struct {
	noun  string
	items []listedExtension
	// old is true when WP-CLI is too old to tell blocked updates apart.
	old     bool
	notices []string
	// crash is the PHP error that stopped the first attempt, if site code
	// crashed. The list was then read without site code.
	crash string
}

// readExtensions runs "wp plugin list" or "wp theme list" (noun is "plugin" or
// "theme") with site code loaded, because commercial extensions report their
// updates only when loaded. If the site code crashes with a PHP fatal error, it
// retries once without site code and sets crash.
//
// When the retry fails too, the first error is returned along with a list
// that has only crash set.
func (s *Set) readExtensions(ctx context.Context, noun string) (extensionList, error) {
	info, err := s.cliInfo(ctx)
	if err != nil {
		return extensionList{}, fmt.Errorf("read the WP-CLI information: %w", err)
	}

	sub := []string{noun, "list"}
	loadCode := !s.env.StrictReadOnly
	if s.env.StrictReadOnly {
		sub = append(sub, "--skip-update-check")
	}
	out, err := s.run(ctx, Command{Argv: s.env.WP.Args(loadCode, sub...), Timeout: updateCheckTimeout})
	var crash string
	if err != nil && loadCode && domain.KindOf(err) == domain.KindSiteFatal {
		crash = phpFatalMessage(err)
		first := err
		out, err = s.run(ctx, Command{Argv: s.env.WP.Args(false, sub...), Timeout: updateCheckTimeout})
		if err != nil {
			return extensionList{crash: crash}, first
		}
	} else if err != nil {
		return extensionList{}, err
	}
	rows, err := wpcli.Decode[[]extensionRow](out.Stdout)
	if err != nil {
		return extensionList{}, err
	}

	l := extensionList{
		noun:  noun,
		old:   !wpcli.AtLeast(info.WPCLIVersion, minBlockedUpdateVersion),
		crash: crash,
	}
	for _, r := range rows {
		l.items = append(l.items, l.classify(r))
	}
	if l.old {
		l.notices = append(l.notices, fmt.Sprintf(
			"WP-CLI %s can't detect blocked updates, so some plugin and theme updates may not be installable. "+
				"Run `wp cli update` to upgrade it, or ask the host to.", info.WPCLIVersion))
	}
	if s.env.StrictReadOnly {
		l.notices = append(l.notices, staleNotice)
	}
	return l, nil
}

func (l extensionList) classify(r extensionRow) listedExtension {
	e := listedExtension{Extension: domain.Extension{Name: r.Name, Status: r.Status, Version: r.Version}}
	switch {
	case r.Update == "available":
		e.hasUpdate, e.newVersion, e.UpdateVersion = true, r.UpdateVersion, r.UpdateVersion
	case r.Update == "unavailable" && !l.old:
		// Not installable here, so the facts don't count it as an update.
		e.newVersion = r.UpdateVersion
		e.block = &domain.UpdateBlock{Kind: l.noun, Name: r.Name, RequiresPHP: r.RequiresPHP, RequiresWP: r.Requires}
	}
	return e
}

func (l extensionList) extensions() []domain.Extension {
	out := make([]domain.Extension, len(l.items))
	for i, e := range l.items {
		out[i] = e.Extension
	}
	return out
}

// blockFacts returns the blocked updates as facts, or, with WP-CLI too old, the
// reason they were not evaluated. Not being able to tell is not a failure.
func (l extensionList) blockFacts(kind domain.FactKind) (*domain.UpdateBlockFacts, []domain.MissingFact) {
	if l.old {
		return nil, []domain.MissingFact{{Kind: kind, Failed: false, Reason: blockedReason}}
	}
	blocks := &domain.UpdateBlockFacts{}
	for _, e := range l.items {
		if e.block != nil {
			blocks.Items = append(blocks.Items, *e.block)
		}
	}
	return blocks, nil
}

// counts are the totals of a list.
type counts struct {
	regular, active, inactive, other int
	mustUse, dropIn                  int
	updates, blocked                 int
}

func (l extensionList) counts() counts {
	var c counts
	for _, e := range l.items {
		switch e.Status {
		case "must-use":
			c.mustUse++
		case "dropin":
			c.dropIn++
		default:
			c.regular++
			switch e.Status {
			case "active", "active-network":
				c.active++
			case "inactive":
				c.inactive++
			default:
				c.other++
			}
		}
		if e.hasUpdate {
			c.updates++
		}
		if e.block != nil {
			c.blocked++
		}
	}
	return c
}

// summary is one line for the progress output.
func (l extensionList) summary() string {
	c := l.counts()
	s := count(c.regular, l.noun)
	if c.updates > 0 {
		s += ", " + count(c.updates, "update")
	}
	if c.blocked > 0 {
		s += fmt.Sprintf(", %d blocked", c.blocked)
	}
	if l.crash != "" {
		s += ", site code crashes"
	}
	return s
}

// content describes the list for the model: the totals, then one line per
// extension. What needs attention comes first (updates, blocked or not, then
// active ones, then the rest), so that a cut drops the least useful lines.
func (l extensionList) content() string {
	var b strings.Builder
	if l.crash != "" {
		fmt.Fprintf(&b, "The site's code crashes when WordPress loads: %s. "+
			"The list was read without loading plugins and themes, so updates of commercial %ss may be missing.\n",
			strings.TrimSuffix(l.crash, "."), l.noun)
	}
	b.WriteString(l.totals() + "\n")
	if l.old {
		b.WriteString("This WP-CLI can't tell blocked updates from installable ones, so some updates may not be installable.\n")
	}

	items := slices.Clone(l.items)
	slices.SortStableFunc(items, func(a, b listedExtension) int { return attention(a) - attention(b) })
	lines := make([]string, len(items))
	for i, e := range items {
		lines[i] = e.line()
	}
	b.WriteString(sanitize.Limit(lines, maxListBytes))
	return b.String()
}

// attention orders lines: 0 for an update, available or blocked, 1 for an
// active extension, 2 for the rest.
func attention(e listedExtension) int {
	switch {
	case e.hasUpdate || e.block != nil:
		return 0
	case e.Status == "active" || e.Status == "active-network":
		return 1
	}
	return 2
}

func (l extensionList) totals() string {
	c := l.counts()
	head := count(c.regular, l.noun)
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{{c.active, "active"}, {c.inactive, "inactive"}, {c.other, "other"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	if len(parts) > 0 {
		head += ": " + strings.Join(parts, ", ")
	}
	head += "."
	var updates []string
	if c.updates > 0 {
		updates = append(updates, count(c.updates, "update")+" available")
	}
	if c.blocked > 0 {
		updates = append(updates, count(c.blocked, "update")+" blocked")
	}
	if len(updates) > 0 {
		head += " " + strings.Join(updates, ", ") + "."
	}
	var also []string
	if c.mustUse > 0 {
		also = append(also, fmt.Sprintf("%d must-use", c.mustUse))
	}
	if c.dropIn > 0 {
		also = append(also, fmt.Sprintf("%d drop-in", c.dropIn))
	}
	if len(also) > 0 {
		head += " Also " + strings.Join(also, " and ") + ", not counted above."
	}
	return head
}

// line is "- name version (status): update 2.0 available".
func (e listedExtension) line() string {
	s := "- " + e.Name
	if e.Version != "" {
		s += " " + e.Version
	}
	s += " (" + e.Status + ")"
	switch {
	case e.hasUpdate:
		s += ": update " + e.newVersion + " available"
	case e.block != nil:
		s += ": update " + e.newVersion + " blocked: " + needs(*e.block)
	}
	return s
}

// needs says what a blocked update requires, as WP-CLI printed it.
func needs(b domain.UpdateBlock) string {
	var reqs []string
	if b.RequiresPHP != "" {
		reqs = append(reqs, "PHP "+b.RequiresPHP)
	}
	if b.RequiresWP != "" {
		reqs = append(reqs, "WordPress "+b.RequiresWP)
	}
	if len(reqs) == 0 {
		return "no requirement was reported"
	}
	return "needs " + strings.Join(reqs, " and ")
}
