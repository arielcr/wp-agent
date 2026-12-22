package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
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
	// minReasonVersion is the first WP-CLI whose plugin list says why each
	// update is unavailable. 2.12 has the field too, but it names a WordPress
	// version for every update that the update check holds back, and it can
	// carry the reason of one row over to the next. Themes are left out: 3.0
	// marks a theme unavailable only for a PHP or WordPress requirement, which
	// requires and requires_php already show.
	minReasonVersion = "3.0"
	// pluginFields are the columns of the plugin list on WP-CLI 3.x: those that
	// extensionRow reads. Naming them replaces the default columns, so
	// requires and requires_php are named too.
	pluginFields = "--fields=name,status,update,version,update_version,requires,requires_php,update_unavailable_reason"
	// noPackageReason starts WP-CLI 3.x's reason for an update that the update
	// check offers without a download package: "Update file not provided.
	// Contact author for more details".
	noPackageReason = "Update file not provided"
	// maxListBytes caps the lines of a plugin or theme list in a tool's content.
	maxListBytes = 8000

	blockedReason = "WP-CLI version too old"
	staleNotice   = "Update data may be stale: --strict-read-only skips the update check."
	// strictReason is the reason a check gives when --strict-read-only turns
	// it off.
	strictReason = "turned off by --strict-read-only"
)

// looseString is a column that WP-CLI prints as a string but that odd sites
// fill with a number, a boolean or null, so that one bad row does not lose the
// list. A number reads as its text, anything else that is not a string as "".
// The "update" column of must-use plugins and drop-ins is the boolean false.
type looseString string

// UnmarshalJSON implements json.Unmarshaler.
func (l *looseString) UnmarshalJSON(b []byte) error {
	var s string
	var n json.Number
	switch {
	case json.Unmarshal(b, &s) == nil:
		*l = looseString(s)
	case json.Unmarshal(b, &n) == nil:
		*l = looseString(n)
	default:
		*l = ""
	}
	return nil
}

// extensionRow is a row of "wp plugin list" or "wp theme list" with WP-CLI's
// default columns. WP-CLI 2.12 and later add requires and requires_php by
// themselves when an update is blocked. On WP-CLI 3.x, the plugin list names
// its columns (pluginFields), to add the reason an update is unavailable.
type extensionRow struct {
	Name              string      `json:"name"`
	Status            string      `json:"status"`
	Version           looseString `json:"version"`
	Update            looseString `json:"update"`
	UpdateVersion     looseString `json:"update_version"`
	Requires          looseString `json:"requires"`
	RequiresPHP       looseString `json:"requires_php"`
	UnavailableReason looseString `json:"update_unavailable_reason"`
}

// listedExtension is one row, ready for facts and content.
type listedExtension struct {
	domain.Extension
	// newVersion is the version of the update as WP-CLI printed it. It is
	// kept for the content: a blocked update has no UpdateVersion in the facts.
	newVersion string
	hasUpdate  bool
	block      *domain.UpdateBlock
	// met are the requirements of a blocked update that WP-CLI printed and the
	// site meets, such as "WordPress 6.5". The block leaves them out.
	met []string
	// otherUpdate is an "update" value that is not one of the known ones,
	// shown as printed.
	otherUpdate string
}

// extensionList is what list_plugins and list_themes read.
type extensionList struct {
	noun  string
	items []listedExtension
	// old is true when WP-CLI is too old to tell blocked updates apart.
	old bool
	// reasons is true when the rows say why an update is unavailable: a
	// plugin list on WP-CLI 3.x.
	reasons bool
	notices []string
	// crash is the PHP error that stopped the first attempt, if site code
	// crashed. The list was then read without site code.
	crash string
	// unreadable is why the retry without site code failed, so that there is
	// no list. It is set only together with crash and the error that
	// readExtensions returns.
	unreadable error
}

// readExtensions runs "wp plugin list" or "wp theme list" (noun is "plugin" or
// "theme") with site code loaded, because commercial extensions report their
// updates only when loaded. If the site code crashes with a PHP fatal error, it
// retries once without site code and sets crash.
//
// When the retry fails, or prints something that is not a list, the error is
// the retry's, and the returned list has crash and unreadable set. The first
// error is not returned: it is the crash, which crash already holds.
func (s *Set) readExtensions(ctx context.Context, noun string) (extensionList, error) {
	info, err := s.cliInfo(ctx)
	if err != nil {
		return extensionList{}, withStep("read the WP-CLI information", err)
	}
	wp, err := s.wp(ctx)
	if err != nil {
		return extensionList{}, err
	}

	sub := []string{noun, "list"}
	loadCode := !s.env.StrictReadOnly
	if s.env.StrictReadOnly {
		sub = append(sub, "--skip-update-check")
	}
	reasons := noun == "plugin" && wpcli.AtLeast(info.WPCLIVersion, minReasonVersion)
	if reasons {
		sub = append(sub, pluginFields)
	}
	out, err := s.run(ctx, Command{Argv: wp.Args(loadCode, sub...), Timeout: updateCheckTimeout})
	var crash string
	var fatal *siteFatalError
	if loadCode && errors.As(err, &fatal) {
		crash = fatal.PHP
		out, err = s.run(ctx, Command{Argv: wp.Args(false, sub...), Timeout: updateCheckTimeout})
	}
	var rows []extensionRow
	if err == nil {
		rows, err = wpcli.Decode[[]extensionRow](out.Stdout)
	}
	if err != nil {
		return extensionList{crash: crash, unreadable: err}, err
	}

	l := extensionList{
		noun:    noun,
		old:     !wpcli.AtLeast(info.WPCLIVersion, minBlockedUpdateVersion),
		reasons: reasons,
		crash:   crash,
	}
	for _, r := range rows {
		l.items = append(l.items, l.classify(r))
	}
	s.dropMetRequirements(ctx, info.PHPVersion, l.items)
	if l.old {
		l.notices = append(l.notices, oldNotice(info.WPCLIVersion))
	}
	if s.env.StrictReadOnly {
		l.notices = append(l.notices, staleNotice)
	}
	return l, nil
}

// dropMetRequirements moves the requirements that the site meets out of each
// blocked update. WP-CLI prints the requirements of an update, or of the
// installed version when the update has none, whether the site meets them or
// not: it blocks an update for one of them, or for a reason it doesn't print.
// They are compared with the PHP version that WP-CLI runs with and with the
// WordPress version, which is read only if a block names one. A version that
// can't be read keeps the requirement, as printed.
func (s *Set) dropMetRequirements(ctx context.Context, php string, items []listedExtension) {
	var wp string
	var wpRead bool
	for i := range items {
		e := &items[i]
		if e.block == nil {
			continue
		}
		if req := e.block.RequiresPHP; req != "" && wpcli.AtLeast(php, req) {
			e.met = append(e.met, "PHP "+req)
			e.block.RequiresPHP = ""
		}
		req := e.block.RequiresWP
		if req == "" {
			continue
		}
		if !wpRead {
			// A failure leaves the requirement as printed. The list itself was
			// read, and a lost connection fails the next command anyway.
			wp, _ = s.coreVersion(ctx)
			wpRead = true
		}
		if meetsWordPress(wp, req) {
			e.met = append(e.met, "WordPress "+req)
			e.block.RequiresWP = ""
		}
	}
}

// meetsWordPress reports whether a WordPress version meets a requirement as
// WP-CLI judges it, with PHP's version_compare. A pre-release such as 7.3-RC1
// comes before its release there, so it meets only a requirement for an older
// release: 7.2, not 7.3.
func meetsWordPress(version, required string) bool {
	if !wpcli.AtLeast(version, required) {
		return false
	}
	if strings.Contains(version, "-") {
		return !wpcli.AtLeast(required, version)
	}
	return true
}

// oldNotice warns that blocked updates can't be detected. It is the same
// text from list_plugins and list_themes, so a report shows it once.
func oldNotice(version string) string {
	what := "WP-CLI " + version + " can't detect blocked updates"
	// AtLeast is false for a version it can't read, and true for 0 or more.
	if !wpcli.AtLeast(version, "0") {
		what = "The WP-CLI version is unknown, so blocked updates can't be detected"
	}
	return what + ", so some plugin and theme updates may not be installable. " +
		"Run `wp cli update` to upgrade it, or ask the host to."
}

func (l extensionList) classify(r extensionRow) listedExtension {
	e := listedExtension{Extension: domain.Extension{Name: r.Name, Status: r.Status}}
	e.Version = string(r.Version)
	switch {
	case r.Update == "available":
		e.hasUpdate, e.newVersion, e.UpdateVersion = true, string(r.UpdateVersion), string(r.UpdateVersion)
	case r.Update == "unavailable" && !l.old:
		// Not installable here, so the facts don't count it as an update.
		e.newVersion = string(r.UpdateVersion)
		e.block = &domain.UpdateBlock{
			Kind: l.noun, Name: r.Name, RequiresPHP: string(r.RequiresPHP), RequiresWP: string(r.Requires),
			NoPackage: l.reasons && strings.HasPrefix(string(r.UnavailableReason), noPackageReason),
		}
	case r.Update != "" && r.Update != "none":
		e.otherUpdate = string(r.Update)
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
	s := format.Count(c.regular, l.noun)
	if c.updates > 0 {
		s += ", " + format.Count(c.updates, "update")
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
			l.crash, l.noun)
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
	head := format.Count(c.regular, l.noun)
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
		updates = append(updates, format.Count(c.updates, "update")+" available")
	}
	if c.blocked > 0 {
		updates = append(updates, format.Count(c.blocked, "update")+" blocked")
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
		s += ": update "
		if e.newVersion != "" {
			s += e.newVersion + " "
		}
		s += "blocked: " + needs(*e.block, e.met)
		if e.block.NoPackage {
			s += `; no update file is provided (WP-CLI: "` + noPackageReason + `")`
		}
	case e.otherUpdate != "":
		s += fmt.Sprintf(": update status %q", e.otherUpdate)
	}
	return s
}

// needs says what a blocked update requires that the site doesn't meet, or,
// when it meets every requirement WP-CLI printed, which ones those were.
func needs(b domain.UpdateBlock, met []string) string {
	var reqs []string
	if b.RequiresPHP != "" {
		reqs = append(reqs, "PHP "+b.RequiresPHP)
	}
	if b.RequiresWP != "" {
		reqs = append(reqs, "WordPress "+b.RequiresWP)
	}
	switch {
	case len(reqs) > 0:
		return "needs " + strings.Join(reqs, " and ")
	case len(met) > 0:
		return "the site meets the requirements WP-CLI printed (" + strings.Join(met, " and ") + ")"
	}
	return "no requirement was reported"
}
