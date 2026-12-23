package render

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func jsonOf(t *testing.T, r domain.Report) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, JSON(&b, r))
	return b.String()
}

func TestJSONGolden(t *testing.T) {
	tests := []struct {
		name   string
		report domain.Report
	}{
		{"audit-no-model", fullReport()},
		{"audit-model", investigatedReport()},
		{"audit-empty", baseReport()},
		{"audit-failed", failedReport()},
		{"audit-incomplete", incompleteReport()},
		{"ask", askReport()},
		{"ask-no-answer", askNoAnswerReport()},
		{"ask-changes", askChangesReport()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := jsonOf(t, tc.report)
			file := filepath.Join("testdata", "json-"+tc.name+".golden")
			if *update {
				require.NoError(t, os.WriteFile(file, []byte(got), 0o600))
			}
			want, err := os.ReadFile(file) //nolint:gosec // A fixed name in testdata.
			require.NoError(t, err)
			assert.Equal(t, string(want), got)
			assert.True(t, json.Valid([]byte(got)))
		})
	}
}

// TestJSONContract pins the schema beyond the bytes: the keys that version 1
// promises, and the type of each.
func TestJSONContract(t *testing.T) {
	for name, r := range map[string]domain.Report{
		"audit": investigatedReport(), "empty": baseReport(), "ask": askReport(), "changes": askChangesReport(),
	} {
		t.Run(name, func(t *testing.T) {
			var doc map[string]any
			require.NoError(t, json.Unmarshal([]byte(jsonOf(t, r)), &doc))

			assert.Len(t, doc, 16, "the top-level keys")
			assert.IsType(t, true, doc["mutating_offered"])
			assert.Equal(t, r.MutatingOffered, doc["mutating_offered"])
			assert.EqualValues(t, 1, doc["schema_version"])
			for _, k := range []string{"mode", "generated_at", "question", "summary"} {
				assert.IsType(t, "", doc[k], k)
			}
			for _, k := range []string{"checks", "planned_checks"} {
				assert.IsType(t, float64(0), doc[k], k)
			}
			for _, k := range []string{"findings", "explanations", "observations", "not_evaluated", "notices", "actions"} {
				assert.IsType(t, []any{}, doc[k], "%s is a list, never null", k)
			}
			site := requireObject(t, doc["site"])
			assert.Len(t, site, 2)
			assert.IsType(t, "", site["name"])
			assert.IsType(t, "", site["url"])

			_, err := time.Parse(time.RFC3339, doc["generated_at"].(string))
			require.NoError(t, err)
			assert.Regexp(t, `Z$`, doc["generated_at"], "UTC")

			inv := requireObject(t, doc["investigation"])
			assert.Len(t, inv, 5)
			assert.IsType(t, "", inv["status"])
			assert.IsType(t, "", inv["reason"])
			assert.IsType(t, float64(0), inv["iterations"])
			assert.IsType(t, []any{}, inv["models"])
			usage := requireObject(t, inv["usage"])
			assert.Len(t, usage, 4)
			for _, k := range []string{"input", "output", "cache_read", "cache_write"} {
				assert.IsType(t, float64(0), usage[k], k)
			}

			for _, f := range doc["findings"].([]any) {
				f := requireObject(t, f)
				assert.Len(t, f, 6)
				for _, k := range []string{"id", "rule_id", "title", "detail", "recommendation"} {
					assert.IsType(t, "", f[k], k)
				}
				assert.Contains(t, []any{"info", "warning", "critical"}, f["severity"], "severity is text")
			}
			for _, e := range doc["explanations"].([]any) {
				e := requireObject(t, e)
				assert.Len(t, e, 3)
				for _, k := range []string{"finding_id", "cause", "recommendation"} {
					assert.IsType(t, "", e[k], k)
				}
			}
			for _, o := range doc["observations"].([]any) {
				o := requireObject(t, o)
				assert.Len(t, o, 3)
				for _, k := range []string{"title", "detail", "evidence"} {
					assert.IsType(t, "", o[k], k)
				}
			}
			for _, a := range doc["actions"].([]any) {
				a := requireObject(t, a)
				assert.Len(t, a, 6)
				for _, k := range []string{"tool", "description", "params", "outcome", "reason", "summary"} {
					assert.IsType(t, "", a[k], k)
				}
				assert.Contains(t, []any{"performed", "failed", "denied"}, a["outcome"])
			}
			for _, s := range doc["not_evaluated"].([]any) {
				s := requireObject(t, s)
				assert.Len(t, s, 2)
				assert.IsType(t, "", s["rule_id"])
				missing := s["missing"].([]any)
				assert.NotEmpty(t, missing)
				for _, m := range missing {
					m := requireObject(t, m)
					assert.Len(t, m, 4)
					assert.IsType(t, "", m["kind"])
					assert.IsType(t, true, m["failed"])
					assert.IsType(t, "", m["reason"])
					assert.IsType(t, "", m["tool"])
				}
			}
		})
	}
}

func requireObject(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	require.True(t, ok, "%v is not an object", v)
	return m
}

// The model's text stays in its own fields: an explanation never goes into a
// finding.
func TestJSONKeepsTheModelApart(t *testing.T) {
	var doc struct {
		Findings []map[string]any `json:"findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(jsonOf(t, investigatedReport())), &doc))
	for _, f := range doc.Findings {
		assert.NotContains(t, f, "cause")
		assert.NotContains(t, f, "explanation")
	}
}

func TestJSONTimeIsUTC(t *testing.T) {
	r := baseReport()
	r.GeneratedAt = time.Date(2026, time.December, 21, 20, 40, 12, 0, time.FixedZone("x", 2*3600))

	assert.Contains(t, jsonOf(t, r), `"generated_at": "2026-12-21T18:40:12Z"`)
}

func TestJSONReturnsWriteErrors(t *testing.T) {
	require.ErrorIs(t, JSON(brokenWriter{}, baseReport()), errBroken)
}

func TestJSONError(t *testing.T) {
	var b bytes.Buffer
	require.NoError(t, JSONError(&b, "config", "no site named \"x\"", 2))

	want := "{\n  \"schema_version\": 1,\n  \"error\": {\n    \"kind\": \"config\",\n    \"message\": \"no site named \\\"x\\\"\"\n  },\n  \"exit_code\": 2\n}\n"
	assert.Equal(t, want, b.String())
}
