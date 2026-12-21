package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

var (
	dbSizeArgv    = acme.Args(false, "db", "size", "--tables", "--all-tables-with-prefix")
	optionListArg = acme.Args(false, "option", "list", "--fields=option_name,size_bytes,autoload")
	transientsArg = acme.Args(false, "option", "list", "--transients", "--fields=option_name,size_bytes,autoload")
)

func dbRunner(t *testing.T, tables, options string) *fakeRunner {
	t.Helper()
	return newFakeRunner(t).
		Answer(constantsArgv, Output{Stdout: fixture(t, "3.0", "config_list.json")}).
		Answer(dbSizeArgv, Output{Stdout: tables}).
		Answer(optionListArg, Output{Stdout: options}).
		Answer(transientsArg, Output{Stdout: `[]`})
}

func TestDBOverview(t *testing.T) {
	tables := `[{"Name":"wp_posts","Size":"65536 B"},{"Name":"wp_view","Size":""},{"Name":"wp_options","Size":"3702784 B"},{"Name":"wp_a","Size":"65536 B"}]`
	options := `[
	{"option_name":"siteurl","size_bytes":"1000","autoload":"yes"},
	{"option_name":"big","size_bytes":"2000000","autoload":"auto-on"},
	{"option_name":"alpha","size_bytes":"1000","autoload":"on"},
	{"option_name":"mid","size_bytes":"5","autoload":"auto"},
	{"option_name":"off","size_bytes":"900","autoload":"off"},
	{"option_name":"no","size_bytes":"900","autoload":"no"}]`
	transients := `[
	{"option_name":"_transient_a","size_bytes":"10","autoload":"off"},
	{"option_name":"_transient_timeout_a","size_bytes":"10","autoload":"off"},
	{"option_name":"_site_transient_b","size_bytes":"10","autoload":"off"},
	{"option_name":"_site_transient_timeout_b","size_bytes":"10","autoload":"off"},
	{"option_name":"_transient_c","size_bytes":"10","autoload":"on"}]`
	r := dbRunner(t, tables, options).Answer(transientsArg, Output{Stdout: transients})

	res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, [][]string{constantsArgv, dbSizeArgv, optionListArg, transientsArg}, argvs(r))
	assert.Equal(t, 32<<20, int(r.Calls[2].MaxOutput))
	assert.Equal(t, 32<<20, int(r.Calls[3].MaxOutput))
	f := res.Facts
	assert.Equal(t, []domain.Table{
		{Name: "wp_options", Suffix: "options", Bytes: 3702784},
		{Name: "wp_a", Suffix: "a", Bytes: 65536},
		{Name: "wp_posts", Suffix: "posts", Bytes: 65536},
		{Name: "wp_view", Suffix: "view", Bytes: 0},
	}, f.Tables.Items)
	assert.Equal(t, &domain.OptionFacts{
		Autoloaded: []domain.Option{
			{Name: "big", Bytes: 2000000},
			{Name: "alpha", Bytes: 1000},
			{Name: "siteurl", Bytes: 1000},
			{Name: "_transient_c", Bytes: 10},
			{Name: "mid", Bytes: 5},
		},
		AutoloadedBytes: 2002015,
		Transients:      3,
	}, f.Options)
	assert.Empty(t, f.Missing)
	assert.Equal(t, "4 tables, 2.0 MB autoloaded", res.Summary)

	assert.Contains(t, res.Content, "4 tables with the prefix wp_, 3.8 MB in total")
	assert.Contains(t, res.Content, "- wp_options: 3.7 MB")
	assert.Contains(t, res.Content, "tables of another install")
	assert.Contains(t, res.Content, "5 autoloaded options, 2.0 MB in total")
	assert.Contains(t, res.Content, "list_autoloaded_options")
	assert.Contains(t, res.Content, "3 transients in the database")
	assert.Contains(t, res.Content, "external object cache")
	for _, name := range []string{"siteurl", "alpha", "big", "_transient_c"} {
		assert.NotContains(t, res.Content, name, "option names are for list_autoloaded_options")
	}
}

func TestDBOverviewDoesNotRequestValues(t *testing.T) {
	r := dbRunner(t, `[]`, `[]`)

	_, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	for _, c := range r.Calls {
		assert.NotContains(t, strings.Join(c.Argv, " "), "option_value")
		assert.NotContains(t, strings.Join(c.Argv, " "), "--show-size")
	}
}

func TestDBOverviewDecodesEveryFixture(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			r := dbRunner(t, fixture(t, v, "db_size.json"), fixture(t, v, "option_list.json")).
				Answer(transientsArg, Output{Stdout: fixture(t, v, "option_list_transients.json")})

			res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

			require.NoError(t, err)
			require.Len(t, res.Facts.Tables.Items, 13)
			assert.Equal(t, domain.Table{Name: "wp_options", Suffix: "options", Bytes: 3702784}, res.Facts.Tables.Items[0])
			assert.Contains(t, tableSuffixes(res.Facts.Tables), "woocommerce_sessions")
			require.NotEmpty(t, res.Facts.Options.Autoloaded)
			assert.Equal(t, "acme_cache_01", res.Facts.Options.Autoloaded[0].Name, "the largest first")
			assert.Greater(t, res.Facts.Options.AutoloadedBytes, int64(2400000))
			assert.Positive(t, res.Facts.Options.Transients, "the demo has transients")
			assert.Empty(t, res.Facts.Missing)
		})
	}
}

func tableSuffixes(f *domain.TableFacts) []string {
	var out []string
	for _, tb := range f.Items {
		out = append(out, tb.Suffix)
	}
	return out
}

func TestDBOverviewShowsTheTenLargestTables(t *testing.T) {
	var rows []string
	for i := 1; i <= 12; i++ {
		rows = append(rows, fmt.Sprintf(`{"Name":"wp_t%02d","Size":"%d B"}`, i, i*1000))
	}
	r := dbRunner(t, "["+strings.Join(rows, ",")+"]", `[]`)

	res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(res.Content, "- wp_t12: 12.0 kB"))
	assert.Contains(t, res.Content, "- wp_t03: 3.0 kB")
	assert.NotContains(t, res.Content, "wp_t02")
	assert.Len(t, res.Facts.Tables.Items, 12, "the facts keep every table")
}

func TestDBOverviewSizesAreForgiving(t *testing.T) {
	tables := `[{"Name":"wp_a","Size":"12 B"},{"Name":"wp_b","Size":null},{"Name":"wp_c","Size":"x"},{"Name":"wp_d","Size":7},{"Name":"wp_e","Size":"-3 B"}]`
	options := `[{"option_name":"a","size_bytes":null,"autoload":"on"},{"option_name":"b","size_bytes":"oops","autoload":"on"},{"option_name":"c","size_bytes":42,"autoload":"on"}]`
	r := dbRunner(t, tables, options)

	res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	got := map[string]int64{}
	for _, tb := range res.Facts.Tables.Items {
		got[tb.Suffix] = tb.Bytes
	}
	assert.Equal(t, map[string]int64{"a": 12, "b": 0, "c": 0, "d": 7, "e": 0}, got)
	assert.Equal(t, int64(42), res.Facts.Options.AutoloadedBytes)
}

func TestDBOverviewIsDeterministic(t *testing.T) {
	options := `[{"option_name":"b","size_bytes":"1","autoload":"on"},{"option_name":"a","size_bytes":"1","autoload":"on"}]`
	var first domain.Facts
	for i := 0; i < 5; i++ {
		res, err := testSet(t, dbRunner(t, `[]`, options)).dbOverview().Execute(context.Background(), nil)
		require.NoError(t, err)
		if i == 0 {
			first = res.Facts
		}
		assert.Equal(t, first, res.Facts)
	}
	assert.Equal(t, []domain.Option{{Name: "a", Bytes: 1}, {Name: "b", Bytes: 1}}, first.Options.Autoloaded)
}

func TestOptionListIsCached(t *testing.T) {
	r := dbRunner(t, `[]`, `[{"option_name":"a","size_bytes":"1","autoload":"on"}]`)
	s := testSet(t, r)

	first, err := s.optionList(context.Background())
	require.NoError(t, err)
	again, err := s.optionList(context.Background())
	require.NoError(t, err)

	assert.Equal(t, []optionEntry{{Name: "a", Bytes: 1, Autoloaded: true}}, first)
	assert.Equal(t, first, again)
	assert.Equal(t, 1, r.Count(optionListArg))
}

func TestOptionListFailureIsNotCached(t *testing.T) {
	r := newFakeRunner(t).Answer(optionListArg, Output{ExitCode: 1, Stderr: "Error: nope"}).Answer(transientsArg, Output{Stdout: `[]`})
	s := testSet(t, r)

	_, err := s.optionList(context.Background())
	require.Error(t, err)
	r.Answer(optionListArg, Output{Stdout: `[]`})
	_, err = s.optionList(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 2, r.Count(optionListArg))
}

func TestDBOverviewKeepsTheOtherHalfWhenOneCommandFails(t *testing.T) {
	failed := Output{ExitCode: 1, Stderr: "Error: boom"}
	t.Run("tables fail", func(t *testing.T) {
		r := dbRunner(t, ``, `[{"option_name":"a","size_bytes":"2000","autoload":"on"}]`).Answer(dbSizeArgv, failed)

		res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

		require.NoError(t, err)
		assert.Nil(t, res.Facts.Tables)
		require.NotNil(t, res.Facts.Options)
		require.Len(t, res.Facts.Missing, 1)
		assert.Equal(t, domain.FactTables, res.Facts.Missing[0].Kind)
		assert.True(t, res.Facts.Missing[0].Failed)
		assert.Contains(t, res.Facts.Missing[0].Reason, "boom")
		assert.Contains(t, res.Content, "could not be read")
		assert.Contains(t, res.Content, "1 autoloaded option, 2.0 kB")
		assert.Equal(t, "2.0 kB autoloaded", res.Summary)
	})
	t.Run("options fail", func(t *testing.T) {
		r := dbRunner(t, `[{"Name":"wp_a","Size":"5 B"}]`, ``).Answer(optionListArg, failed)

		res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

		require.NoError(t, err)
		require.NotNil(t, res.Facts.Tables)
		assert.Nil(t, res.Facts.Options)
		require.Len(t, res.Facts.Missing, 1)
		assert.Equal(t, domain.FactOptions, res.Facts.Missing[0].Kind)
		assert.True(t, res.Facts.Missing[0].Failed)
		assert.Equal(t, "1 table", res.Summary)
	})
	t.Run("bad output counts as a failure", func(t *testing.T) {
		r := dbRunner(t, `not json`, `[]`)

		res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

		require.NoError(t, err)
		assert.Equal(t, domain.FactTables, res.Facts.Missing[0].Kind)
		assert.NotNil(t, res.Facts.Options)
	})
}

func TestAutoloadedTransientsCountInBothTotals(t *testing.T) {
	r := dbRunner(t, `[]`, `[{"option_name":"a","size_bytes":"100","autoload":"on"}]`).
		Answer(transientsArg, Output{Stdout: `[{"option_name":"_transient_x","size_bytes":"50","autoload":"yes"},{"option_name":"_transient_timeout_x","size_bytes":"10","autoload":"no"}]`})

	res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, int64(150), res.Facts.Options.AutoloadedBytes)
	assert.Equal(t, 1, res.Facts.Options.Transients)
	assert.Contains(t, res.Content, "2 autoloaded options")
}

func TestOptionsFailWhenTransientsCannotBeRead(t *testing.T) {
	r := dbRunner(t, `[{"Name":"wp_a","Size":"5 B"}]`, `[{"option_name":"a","size_bytes":"100","autoload":"on"}]`).
		Answer(transientsArg, Output{ExitCode: 1, Stderr: "Error: transients"})
	s := testSet(t, r)

	res, err := s.dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Nil(t, res.Facts.Options, "a partial total would be wrong")
	require.Len(t, res.Facts.Missing, 1)
	assert.Equal(t, domain.FactOptions, res.Facts.Missing[0].Kind)
	assert.Contains(t, res.Facts.Missing[0].Reason, "transients")
	_, err = s.optionList(context.Background())
	require.Error(t, err)
	assert.Equal(t, 2, r.Count(optionListArg), "nothing is cached after a failure")
}

func TestDBOverviewTablesOfAnotherInstall(t *testing.T) {
	r := dbRunner(t, `[{"Name":"wp_posts","Size":"10 B"},{"Name":"wp_stg_posts","Size":"20 B"}]`, `[]`)

	res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, []domain.Table{
		{Name: "wp_stg_posts", Suffix: "stg_posts", Bytes: 20},
		{Name: "wp_posts", Suffix: "posts", Bytes: 10},
	}, res.Facts.Tables.Items)
	assert.Contains(t, res.Content, "2 tables with the prefix wp_")
}

func TestDBOverviewFailsWithTheFirstErrorWhenBothFail(t *testing.T) {
	r := dbRunner(t, ``, ``).
		Answer(dbSizeArgv, Output{ExitCode: 1, Stderr: "Error: first"}).
		Answer(optionListArg, Output{ExitCode: 1, Stderr: "Error: second"})

	_, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "first")
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
}

func TestDBOverviewStopsWhenTheRunIsOver(t *testing.T) {
	t.Run("connection lost on the tables", func(t *testing.T) {
		lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "the connection was lost"}
		r := dbRunner(t, ``, `[]`).Fail(dbSizeArgv, lost)

		_, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

		require.Error(t, err)
		assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
		assert.Zero(t, r.Count(optionListArg), "the second command does not run")
	})
	t.Run("connection lost on the options", func(t *testing.T) {
		lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "the connection was lost"}
		r := dbRunner(t, `[{"Name":"wp_a","Size":"5 B"}]`, ``).Fail(optionListArg, lost)

		_, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

		assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err), "not a result with a missing fact")
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := dbRunner(t, ``, `[]`).Fail(dbSizeArgv, errors.New("killed"))

		_, err := testSet(t, r).dbOverview().Execute(ctx, nil)

		require.Error(t, err)
		assert.Zero(t, r.Count(optionListArg))
	})
}

func TestDBOverviewWithoutTablePrefix(t *testing.T) {
	for name, config := range map[string]string{
		"missing": `[{"name":"WP_DEBUG","value":false,"type":"constant"}]`,
		"empty":   `[{"name":"table_prefix","value":"","type":"variable"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			r := dbRunner(t, ``, `[]`).Answer(constantsArgv, Output{Stdout: config})

			res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Nil(t, res.Facts.Tables)
			require.Len(t, res.Facts.Missing, 1)
			assert.Equal(t, domain.FactTables, res.Facts.Missing[0].Kind)
			assert.True(t, res.Facts.Missing[0].Failed)
			assert.Contains(t, res.Facts.Missing[0].Reason, "table prefix")
			assert.Zero(t, r.Count(dbSizeArgv))
			assert.NotNil(t, res.Facts.Options)
		})
	}
}

func TestDBOverviewWhenConstantsFail(t *testing.T) {
	r := dbRunner(t, ``, `[]`).Answer(constantsArgv, Output{ExitCode: 1, Stderr: "Error: no config"})

	res, err := testSet(t, r).dbOverview().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, domain.FactTables, res.Facts.Missing[0].Kind)
	assert.Contains(t, res.Facts.Missing[0].Reason, "no config")
}

func TestDBOverviewRejectsParameters(t *testing.T) {
	_, err := testSet(t, newFakeRunner(t)).dbOverview().Execute(context.Background(), []byte(`{"x":1}`))
	assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
}

func TestFormatBytes(t *testing.T) {
	for in, want := range map[int64]string{
		0: "0 B", 999: "999 B", 1000: "1.0 kB", 1500: "1.5 kB", 2400000: "2.4 MB",
		999949: "999.9 kB", 999950: "1.0 MB", 3702784: "3.7 MB", 5e9: "5.0 GB", 2e12: "2.0 TB", 3e15: "3000.0 TB", -5: "0 B",
	} {
		assert.Equal(t, want, formatBytes(in), "%d", in)
	}
}
