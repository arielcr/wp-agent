package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const (
	// maxOptionOutput is how much "wp option list" may print. Sites with tens
	// of thousands of transients exceed the default.
	maxOptionOutput = 32 << 20
	// largestTables is how many tables the content names.
	largestTables = 10
)

// dbOverview is the db_overview tool.
type dbOverview struct{ set *Set }

func (s *Set) dbOverview() *dbOverview { return &dbOverview{set: s} }

func (*dbOverview) Name() string { return "db_overview" }

func (*dbOverview) Description() string {
	return "Report the size of the database: the number and total size of the tables with the site's prefix, " +
		"with the ten largest. They can include tables of another install in the same database whose prefix starts with it. " +
		"Also the number and total size of autoloaded options, and the number of transients stored in the database. " +
		"It names no options: list_autoloaded_options shows them. Takes no parameters."
}

func (*dbOverview) Schema() json.RawMessage { return emptySchema() }

func (*dbOverview) Permission() domain.Permission { return domain.PermissionReadOnly }

// tableRow is a row of "wp db size --tables".
type tableRow struct {
	Name string      `json:"Name"`
	Size looseString `json:"Size"`
}

// optionRow is a row of "wp option list" with the fields the audit asks for.
// There is no value: option values can hold secrets.
type optionRow struct {
	Name     string      `json:"option_name"`
	Size     looseString `json:"size_bytes"`
	Autoload looseString `json:"autoload"`
}

// optionEntry is an option, without its value.
type optionEntry struct {
	Name       string
	Bytes      int64
	Autoloaded bool
}

// leadingBytes reads the number at the start of a size such as "65536 B". It
// is right because WP-CLI prints sizes in bytes unless asked for another unit.
// Anything else, including an empty size (a view has none), is 0.
func leadingBytes(s string) int64 {
	s = strings.TrimSpace(s)
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n, err := strconv.ParseInt(s[:end], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// isAutoloaded reports whether an autoload value means the option loads on
// every request. WordPress 6.6 added "auto" and "auto-on" next to "yes" and "on".
func isAutoloaded(v string) bool {
	switch strings.ToLower(v) {
	case "yes", "on", "auto", "auto-on":
		return true
	}
	return false
}

// optionList returns every option's name, size and autoload flag, never its
// value, with the transients. WP-CLI leaves transients out of "option list"
// unless asked, so two commands run, and if either fails so does the list: a
// partial total would be wrong. The first success is kept, and the caller must
// not change the slice.
func (s *Set) optionList(ctx context.Context) ([]optionEntry, error) {
	if s.options != nil {
		return s.options, nil
	}
	list, err := s.readOptions(ctx)
	if err != nil {
		return nil, err
	}
	more, err := s.readOptions(ctx, "--transients")
	if err != nil {
		return nil, withStep("read the transients", err)
	}
	s.options = append(list, more...)
	return s.options, nil
}

// readOptions runs one "wp option list" with the extra flags.
func (s *Set) readOptions(ctx context.Context, flags ...string) ([]optionEntry, error) {
	sub := append([]string{"option", "list"}, flags...)
	sub = append(sub, "--fields=option_name,size_bytes,autoload")
	wp, err := s.wp(ctx)
	if err != nil {
		return nil, err
	}
	out, err := s.run(ctx, Command{Argv: wp.Args(false, sub...), MaxOutput: maxOptionOutput})
	if err != nil {
		return nil, err
	}
	rows, err := wpcli.Decode[[]optionRow](out.Stdout)
	if err != nil {
		return nil, err
	}
	list := make([]optionEntry, len(rows))
	for i, r := range rows {
		list[i] = optionEntry{Name: r.Name, Bytes: leadingBytes(string(r.Size)), Autoloaded: isAutoloaded(string(r.Autoload))}
	}
	return list, nil
}

// isTransient reports whether an option is a transient's value. The
// "_timeout_" options that go with them are not counted. A transient whose own
// name starts with "timeout_" can't be told apart from one of those rows.
func isTransient(name string) bool {
	for _, p := range []string{"_transient_", "_site_transient_"} {
		if strings.HasPrefix(name, p) {
			return !strings.HasPrefix(name, p+"timeout_")
		}
	}
	return false
}

// tableFacts reads the size of every table with the site's prefix.
func (s *Set) tableFacts(ctx context.Context) (*domain.TableFacts, string, error) {
	consts, err := s.constants(ctx)
	if err != nil {
		return nil, "", withStep("read the table prefix", err)
	}
	prefix := consts.Get("table_prefix").String()
	if prefix == "" {
		return nil, "", errors.New("the table prefix is not in wp-config.php, so the site's tables can't be told apart")
	}
	wp, err := s.wp(ctx)
	if err != nil {
		return nil, prefix, err
	}
	out, err := s.run(ctx, Command{Argv: wp.Args(false, "db", "size", "--tables", "--all-tables-with-prefix")})
	if err != nil {
		return nil, prefix, err
	}
	rows, err := wpcli.Decode[[]tableRow](out.Stdout)
	if err != nil {
		return nil, prefix, err
	}
	facts := &domain.TableFacts{}
	for _, r := range rows {
		facts.Items = append(facts.Items, domain.Table{
			Name: r.Name, Suffix: strings.TrimPrefix(r.Name, prefix), Bytes: leadingBytes(string(r.Size)),
		})
	}
	sortBySize(facts.Items, func(t domain.Table) (int64, string) { return t.Bytes, t.Name })
	return facts, prefix, nil
}

// optionFacts summarizes the option list.
func (s *Set) optionFacts(ctx context.Context) (*domain.OptionFacts, error) {
	list, err := s.optionList(ctx)
	if err != nil {
		return nil, err
	}
	facts := &domain.OptionFacts{}
	for _, o := range list {
		if o.Autoloaded {
			facts.Autoloaded = append(facts.Autoloaded, domain.Option{Name: o.Name, Bytes: o.Bytes})
			facts.AutoloadedBytes += o.Bytes
		}
		if isTransient(o.Name) {
			facts.Transients++
		}
	}
	sortBySize(facts.Autoloaded, func(o domain.Option) (int64, string) { return o.Bytes, o.Name })
	return facts, nil
}

// sortBySize sorts largest first, then by name, so results are the same on
// every run. key returns an item's size and name.
func sortBySize[T any](items []T, key func(T) (int64, string)) {
	slices.SortFunc(items, func(a, b T) int {
		ab, an := key(a)
		bb, bn := key(b)
		return cmp.Or(cmp.Compare(bb, ab), strings.Compare(an, bn))
	})
}

// Execute implements agent.Tool.
//
// Two commands feed it. If one fails, the other's facts are kept and only its
// own kind is marked failed, unless the run is over. If both fail, so does the
// tool, with the first error.
func (t *dbOverview) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	s := t.set

	tables, prefix, tablesErr := s.tableFacts(ctx)
	if tablesErr != nil && endsRun(ctx, tablesErr) {
		return agent.Result{}, tablesErr
	}
	options, optionsErr := s.optionFacts(ctx)
	if optionsErr != nil && endsRun(ctx, optionsErr) {
		return agent.Result{}, optionsErr
	}
	if tablesErr != nil && optionsErr != nil {
		return agent.Result{}, tablesErr
	}

	facts := domain.Facts{Tables: tables, Options: options}
	for _, f := range []struct {
		kind domain.FactKind
		err  error
	}{{domain.FactTables, tablesErr}, {domain.FactOptions, optionsErr}} {
		if f.err != nil {
			facts.Missing = append(facts.Missing, domain.MissingFact{Kind: f.kind, Failed: true, Reason: f.err.Error()})
		}
	}
	return agent.Result{
		Content: dbContent(tables, prefix, tablesErr, options, optionsErr),
		Summary: dbSummary(tables, options),
		Facts:   facts,
	}, nil
}

// dbSummary is "23 tables, 2.4 MB autoloaded", with the part that was read.
func dbSummary(tables *domain.TableFacts, options *domain.OptionFacts) string {
	var parts []string
	if tables != nil {
		parts = append(parts, format.Count(len(tables.Items), "table"))
	}
	if options != nil {
		parts = append(parts, format.Bytes(options.AutoloadedBytes)+" autoloaded")
	}
	return strings.Join(parts, ", ")
}

// dbContent states facts and does not judge them: the rules do that.
func dbContent(tables *domain.TableFacts, prefix string, tablesErr error, options *domain.OptionFacts, optionsErr error) string {
	var b strings.Builder
	switch {
	case tablesErr != nil:
		fmt.Fprintf(&b, "The table sizes could not be read: %v\n", tablesErr)
	default:
		var total int64
		for _, tb := range tables.Items {
			total += tb.Bytes
		}
		fmt.Fprintf(&b, "Database: %s with the prefix %s, %s in total. "+
			"They can include tables of another install in the same database whose prefix starts with it.\n",
			format.Count(len(tables.Items), "table"), prefix, format.Bytes(total))
		if len(tables.Items) > 0 {
			b.WriteString("Largest tables:\n")
		}
		for _, tb := range tables.Items[:min(len(tables.Items), largestTables)] {
			fmt.Fprintf(&b, "- %s: %s\n", tb.Name, format.Bytes(tb.Bytes))
		}
	}
	switch {
	case optionsErr != nil:
		fmt.Fprintf(&b, "The options could not be read: %v\n", optionsErr)
	default:
		fmt.Fprintf(&b, "%s, %s in total. list_autoloaded_options shows their names and sizes.\n",
			format.Count(len(options.Autoloaded), "autoloaded option"), format.Bytes(options.AutoloadedBytes))
		fmt.Fprintf(&b, "%s in the database. With an external object cache, transients live there and are not counted.\n",
			format.Count(options.Transients, "transient"))
	}
	return b.String()
}
