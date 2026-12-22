package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

const optionsJSON = `[
	{"option_name":"siteurl","size_bytes":"1000","autoload":"yes"},
	{"option_name":"acme_cache_b","size_bytes":"2000","autoload":"auto-on"},
	{"option_name":"acme_cache_a","size_bytes":"2000","autoload":"on"},
	{"option_name":"acme_cache_big","size_bytes":"900000","autoload":"auto"},
	{"option_name":"acme_cache_off","size_bytes":"5000","autoload":"off"},
	{"option_name":"acme_cache_no","size_bytes":"5000","autoload":"no"},
	{"option_name":"Acme_cache_case","size_bytes":"7","autoload":"yes"}]`

func TestListAutoloadedOptions(t *testing.T) {
	tests := []struct {
		name   string
		params string
		want   []string
		absent []string
	}{
		{"all, largest first then by name", ``, []string{
			"5 autoloaded options, 905 kB in total.",
			"- acme_cache_big: 900 kB", "- acme_cache_a: 2 kB", "- acme_cache_b: 2 kB", "- siteurl: 1 kB", "- Acme_cache_case: 7 B",
		}, []string{"acme_cache_off", "acme_cache_no:"}},
		{"prefix counts the whole prefix, not the limit", `{"prefix":"acme_cache_","limit":2}`, []string{
			"3 autoloaded options starting with the prefix, 904 kB in total.",
			"- acme_cache_big", "- acme_cache_a", "1 more option not listed because of the limit.",
		}, []string{"acme_cache_b:", "siteurl"}},
		{"the prefix is case sensitive", `{"prefix":"Acme"}`, []string{"1 autoloaded option starting with the prefix, 7 B in total."}, []string{"acme_cache_big"}},
		{"a prefix with pattern characters is plain text", `{"prefix":".*"}`, []string{"0 autoloaded options starting with the prefix, 0 B in total."}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := dbRunner(t, `[]`, optionsJSON)
			res, err := testSet(t, r).listAutoloadedOptions().Execute(context.Background(), json.RawMessage(tt.params))
			require.NoError(t, err)
			for _, w := range tt.want {
				assert.Contains(t, res.Content, w)
			}
			for _, a := range tt.absent {
				assert.NotContains(t, res.Content, a)
			}
			assert.Empty(t, res.Facts, "the tool fills no facts")
		})
	}
}

func TestListAutoloadedOptionsReusesTheCachedList(t *testing.T) {
	r := dbRunner(t, `[]`, optionsJSON)
	s := testSet(t, r)
	_, err := s.dbOverview().Execute(context.Background(), nil)
	require.NoError(t, err)
	before := len(r.Calls)

	_, err = s.listAutoloadedOptions().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Len(t, r.Calls, before, "no command after db_overview")
}

func TestListAutoloadedOptionsNeverShowsValues(t *testing.T) {
	r := dbRunner(t, `[]`, `[{"option_name":"secret","size_bytes":"9","autoload":"yes","option_value":"hunter2"}]`)
	res, err := testSet(t, r).listAutoloadedOptions().Execute(context.Background(), nil)
	require.NoError(t, err)
	assert.NotContains(t, res.Content, "hunter2")
}

func TestListAutoloadedOptionsInvalidParams(t *testing.T) {
	tests := []struct{ name, params string }{
		{"limit 0", `{"limit":0}`},
		{"limit 101", `{"limit":101}`},
		{"negative limit", `{"limit":-1}`},
		{"prefix of 201 characters", `{"prefix":"` + strings.Repeat("a", 201) + `"}`},
		{"unknown parameter", `{"name":"x"}`},
		{"wrong type", `{"limit":"5"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t)
			_, err := testSet(t, r).listAutoloadedOptions().Execute(context.Background(), json.RawMessage(tt.params))
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Empty(t, r.Calls)
		})
	}
}

func TestListAutoloadedOptionsAcceptsTheLimits(t *testing.T) {
	for _, params := range []string{`{"limit":1}`, `{"limit":100}`, `{"prefix":"` + strings.Repeat("é", 200) + `"}`} {
		r := dbRunner(t, `[]`, optionsJSON)
		_, err := testSet(t, r).listAutoloadedOptions().Execute(context.Background(), json.RawMessage(params))
		require.NoError(t, err, params)
	}
}

func TestListAutoloadedOptionsFailsWhenTheListCannotBeRead(t *testing.T) {
	r := newFakeRunner(t).Answer(optionListArg, Output{ExitCode: 1, Stderr: "Error: nope"})
	_, err := testSet(t, r).listAutoloadedOptions().Execute(context.Background(), nil)
	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
}

func TestInvestigationToolsFillNoFacts(t *testing.T) {
	var names []string
	for _, tool := range testSet(t, newFakeRunner(t)).Investigation() {
		names = append(names, tool.Name())
		assert.Equal(t, domain.PermissionReadOnly, tool.Permission())
		assert.Nil(t, Provides(tool.Name(), nil), tool.Name())
		for _, banned := range []string{"minimum", "maximum", "minLength", "maxLength"} {
			assert.NotContains(t, string(tool.Schema()), banned, tool.Name())
		}
		assert.True(t, json.Valid(tool.Schema()), tool.Name())
	}
	assert.Equal(t, []string{"list_autoloaded_options", "find_in_code"}, names)
}

func TestListAutoloadedOptionsDescriptionMatchesTheOutput(t *testing.T) {
	assert.NotContains(t, (&listAutoloadedOptions{}).Description(), "in bytes")
}
