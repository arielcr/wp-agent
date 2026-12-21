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
	return "Report the size of the database: the number and total size of the site's tables with the ten largest, " +
		"the number and total size of autoloaded options, and the number of transients stored in the database. " +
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

// leadingBytes reads the number at the start of a size such as "65536 B".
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
// value. The first success is kept, and the caller must not change the slice.
func (s *Set) optionList(ctx context.Context) ([]optionEntry, error) {
	if s.options != nil {
		return s.options, nil
	}
	argv := s.env.WP.Args(false, "option", "list", "--fields=option_name,size_bytes,autoload")
	out, err := s.run(ctx, Command{Argv: argv, MaxOutput: maxOptionOutput})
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
	s.options = list
	return list, nil
}

// isTransient reports whether an option is a transient's value. The
// "_timeout_" options that go with them are not counted.
func isTransient(name string) bool {
	for _, p := range []string{"_transient_", "_site_transient_"} {
		if strings.HasPrefix(name, p) {
			return !strings.HasPrefix(name, p+"timeout_")
		}
	}
	return false
}

// tableFacts reads the size of every table with the site's prefix.
func (s *Set) tableFacts(ctx context.Context) (*domain.TableFacts, error) {
	consts, err := s.constants(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the table prefix: %w", err)
	}
	prefix := consts.Get("table_prefix").String()
	if prefix == "" {
		return nil, errors.New("the table prefix is not in wp-config.php, so the site's tables can't be told apart")
	}
	out, err := s.run(ctx, Command{Argv: s.env.WP.Args(false, "db", "size", "--tables", "--all-tables-with-prefix")})
	if err != nil {
		return nil, err
	}
	rows, err := wpcli.Decode[[]tableRow](out.Stdout)
	if err != nil {
		return nil, err
	}
	facts := &domain.TableFacts{}
	for _, r := range rows {
		facts.Items = append(facts.Items, domain.Table{
			Name: r.Name, Suffix: strings.TrimPrefix(r.Name, prefix), Bytes: leadingBytes(string(r.Size)),
		})
	}
	slices.SortFunc(facts.Items, func(a, b domain.Table) int {
		if a.Bytes != b.Bytes {
			return cmp.Compare(b.Bytes, a.Bytes)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return facts, nil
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
	slices.SortFunc(facts.Autoloaded, func(a, b domain.Option) int {
		if a.Bytes != b.Bytes {
			return cmp.Compare(b.Bytes, a.Bytes)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return facts, nil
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

	tables, tablesErr := s.tableFacts(ctx)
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
		Content: dbContent(tables, tablesErr, options, optionsErr),
		Summary: dbSummary(tables, options),
		Facts:   facts,
	}, nil
}

// dbSummary is "23 tables, 2.4 MB autoloaded", with the part that was read.
func dbSummary(tables *domain.TableFacts, options *domain.OptionFacts) string {
	var parts []string
	if tables != nil {
		parts = append(parts, count(len(tables.Items), "table"))
	}
	if options != nil {
		parts = append(parts, formatBytes(options.AutoloadedBytes)+" autoloaded")
	}
	return strings.Join(parts, ", ")
}

// dbContent states facts and does not judge them: the rules do that.
func dbContent(tables *domain.TableFacts, tablesErr error, options *domain.OptionFacts, optionsErr error) string {
	var b strings.Builder
	switch {
	case tablesErr != nil:
		fmt.Fprintf(&b, "The table sizes could not be read: %v\n", tablesErr)
	default:
		var total int64
		for _, tb := range tables.Items {
			total += tb.Bytes
		}
		fmt.Fprintf(&b, "Database: %s, %s in total.\n", count(len(tables.Items), "table"), formatBytes(total))
		if len(tables.Items) > 0 {
			b.WriteString("Largest tables:\n")
		}
		for _, tb := range tables.Items[:min(len(tables.Items), largestTables)] {
			fmt.Fprintf(&b, "- %s: %s\n", tb.Name, formatBytes(tb.Bytes))
		}
	}
	switch {
	case optionsErr != nil:
		fmt.Fprintf(&b, "The options could not be read: %v\n", optionsErr)
	default:
		fmt.Fprintf(&b, "%s, %s in total. list_autoloaded_options shows their names and sizes.\n",
			count(len(options.Autoloaded), "autoloaded option"), formatBytes(options.AutoloadedBytes))
		fmt.Fprintf(&b, "%s in the database. With an external object cache, transients live there and are not counted.\n",
			count(options.Transients, "transient"))
	}
	return b.String()
}
