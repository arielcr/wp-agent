package rules

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// testNow is the fixed clock of every test.
var testNow = time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)

func clock() time.Time { return testNow }

// ruleByID returns the rule with the given ID.
func ruleByID(t *testing.T, id string) Rule {
	t.Helper()
	for _, r := range All(clock) {
		if r.ID == id {
			return r
		}
	}
	require.Failf(t, "no such rule", "%s", id)
	return Rule{}
}

// run evaluates one rule and requires that it was not skipped.
func run(t *testing.T, id string, f domain.Facts) []domain.Finding {
	t.Helper()
	got, skipped := Evaluate([]Rule{ruleByID(t, id)}, f)
	require.Empty(t, skipped, "rule %s was skipped", id)
	return got
}

// want is what a single-finding rule should give: nil means no finding.
type want struct {
	severity domain.Severity
	title    string
	// detail and recommendation are fragments the text must contain.
	detail         []string
	recommendation []string
}

type ruleCase struct {
	name  string
	facts domain.Facts
	want  *want
}

// runCases checks a table of single-finding cases.
func runCases(t *testing.T, id string, cases []ruleCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, id, tc.facts)
			if tc.want == nil {
				assert.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			f := got[0]
			assert.Equal(t, id, f.ID)
			assert.Equal(t, id, f.RuleID)
			assert.Equal(t, tc.want.severity, f.Severity)
			assert.Equal(t, tc.want.title, f.Title)
			for _, s := range tc.want.detail {
				assert.Contains(t, f.Detail, s)
			}
			for _, s := range tc.want.recommendation {
				assert.Contains(t, f.Recommendation, s)
			}
			assert.NotEmpty(t, f.Recommendation)
		})
	}
}

func plugins(items ...domain.Extension) domain.Facts {
	return domain.Facts{Plugins: &domain.PluginFacts{Items: items}}
}

func header(kv ...string) http.Header {
	h := http.Header{}
	for i := 0; i < len(kv); i += 2 {
		h.Add(kv[i], kv[i+1])
	}
	return h
}
