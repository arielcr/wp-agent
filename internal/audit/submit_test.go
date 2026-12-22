package audit

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// twoFindings are the findings of the submissions below.
var twoFindings = []domain.Finding{{ID: "autoload-size"}, {ID: "leftover-options/acme-cache"}}

func TestSubmitReport(t *testing.T) {
	long := func(n int) string { return strings.Repeat("ä", n) }
	explanation := func(id string) string {
		return fmt.Sprintf(`{"finding_id":%q,"cause":"Left by a removed plugin.","recommendation":""}`, id)
	}
	observation := func(title, evidence string) string {
		return fmt.Sprintf(`{"title":%q,"detail":"","evidence":%q}`, title, evidence)
	}
	many := make([]string, 11)
	for i := range many {
		many[i] = observation(fmt.Sprintf("Observation %d", i+1), "read_error_log")
	}
	tests := []struct {
		name   string
		params string
		// wantErr is part of the error, or "" when the report is accepted.
		wantErr string
		// kept is the valid part of a rejected report.
		kept submission
	}{
		{name: "summary only", params: `{"summary":"Fine."}`},
		{name: "everything", params: `{"summary":"Two causes.","explanations":[` + explanation("autoload-size") + `,` +
			explanation("leftover-options/acme-cache") + `],"observations":[` + observation("Slow cron", "list_cron_events") + `]}`},
		{name: "limits are in characters", params: fmt.Sprintf(`{"summary":%q}`, long(2000))},
		{name: "no summary", params: `{"explanations":[]}`, wantErr: "summary must not be empty"},
		// Sanitizing removes invisible characters, so they don't count as text.
		{name: "invisible summary", params: `{"summary":"\u200b"}`, wantErr: "summary must not be empty"},
		{
			name: "invisible cause", params: `{"summary":"s","explanations":[{"finding_id":"autoload-size","cause":"\u200b\u200d ","recommendation":""}]}`,
			wantErr: "explanations[0]: cause must not be empty", kept: submission{Summary: "s"},
		},
		{
			name: "invisible title", params: `{"summary":"s","observations":[` + observation("\u2060", "list_plugins") + `]}`,
			wantErr: "observations[0]: title must not be empty", kept: submission{Summary: "s"},
		},
		{
			name: "invisible evidence", params: `{"summary":"s","observations":[` + observation("Slow cron", "\ufeff") + `]}`,
			wantErr: "observations[0]: evidence must not be empty", kept: submission{Summary: "s"},
		},
		{name: "blank summary", params: `{"summary":"  \n "}`, wantErr: "summary must not be empty"},
		{
			name: "summary too long", params: fmt.Sprintf(`{"summary":%q,"explanations":[%s]}`, long(2001), explanation("autoload-size")),
			wantErr: "summary has 2001 characters, over the limit of 2000",
			kept:    submission{Explanations: []domain.Explanation{{FindingID: "autoload-size", Cause: "Left by a removed plugin."}}},
		},
		{
			name: "unknown finding", params: `{"summary":"s","explanations":[` + explanation("autoload") + `]}`,
			wantErr: `explanations[0]: unknown finding_id "autoload". The finding IDs of this audit are: autoload-size, leftover-options/acme-cache.`,
			kept:    submission{Summary: "s"},
		},
		{
			name: "explained twice", params: `{"summary":"s","explanations":[` + explanation("autoload-size") + `,` + explanation("autoload-size") + `]}`,
			wantErr: `explanations[1]: "autoload-size" already has an explanation`,
			kept:    submission{Summary: "s", Explanations: []domain.Explanation{{FindingID: "autoload-size", Cause: "Left by a removed plugin."}}},
		},
		{
			name: "no cause", params: `{"summary":"s","explanations":[{"finding_id":"autoload-size","cause":" ","recommendation":"r"}]}`,
			wantErr: "explanations[0]: cause must not be empty", kept: submission{Summary: "s"},
		},
		{
			name: "cause too long", params: fmt.Sprintf(`{"summary":"s","explanations":[{"finding_id":"autoload-size","cause":%q,"recommendation":""}]}`, long(1001)),
			wantErr: "explanations[0]: cause has 1001 characters, over the limit of 1000", kept: submission{Summary: "s"},
		},
		{
			name: "observation without evidence", params: `{"summary":"s","observations":[` + observation("Slow cron", "") + `]}`,
			wantErr: "observations[0]: evidence must not be empty", kept: submission{Summary: "s"},
		},
		{
			name: "observation without title", params: `{"summary":"s","observations":[` + observation("", "list_plugins") + `]}`,
			wantErr: "observations[0]: title must not be empty", kept: submission{Summary: "s"},
		},
		{
			name: "too many observations", params: `{"summary":"s","observations":[` + strings.Join(many, ",") + `]}`,
			wantErr: "11 observations, over the limit of 10",
			kept: func() submission {
				s := submission{Summary: "s"}
				for i := range 10 {
					s.Observations = append(s.Observations, domain.Observation{Title: fmt.Sprintf("Observation %d", i+1), Evidence: "read_error_log"})
				}
				return s
			}(),
		},
		{
			name: "every problem at once", params: `{"summary":"","explanations":[` + explanation("nope") + `],"observations":[` + observation("t", "") + `]}`,
			wantErr: `summary must not be empty; explanations[0]: unknown finding_id "nope"; observations[0]: evidence must not be empty.`,
		},
		{name: "unknown parameter", params: `{"summary":"s","severity":"info"}`, wantErr: `unknown parameter "severity"`},
		{
			name: "unknown nested parameter", params: `{"summary":"s","explanations":[{"finding_id":"autoload-size","cause":"c","recommendation":"r","severity":"info"}]}`,
			wantErr: `unknown parameter "severity"`,
		},
		{name: "wrong type", params: `{"summary":["s"]}`, wantErr: `parameter "summary" must be of type string`},
		{name: "trailing data", params: `{"summary":"s"} {}`, wantErr: "nothing after it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tool := newSubmitTool(twoFindings)

			res, err := tool.Execute(t.Context(), json.RawMessage(tt.params))

			sub, accepted := tool.result()
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.True(t, res.Done)
				assert.True(t, accepted)
				return
			}
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.False(t, res.Done)
			assert.False(t, accepted)
			assert.Equal(t, tt.kept, sub)
		})
	}
}

func TestSubmitRejectionSaysWhatHappensNext(t *testing.T) {
	_, err := newSubmitTool(twoFindings).Execute(t.Context(), json.RawMessage(`{"summary":""}`))

	require.EqualError(t, err, "The report was not accepted: summary must not be empty. "+
		"The finding IDs of this audit are: autoload-size, leftover-options/acme-cache. "+
		"Fix the report and call submit_report again. Until then, its valid parts are kept in case the run ends.")
}

func TestSubmitWithoutFindings(t *testing.T) {
	tool := newSubmitTool(nil)

	_, err := tool.Execute(t.Context(), json.RawMessage(`{"summary":"s","explanations":[{"finding_id":"autoload-size","cause":"c","recommendation":""}]}`))

	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown finding_id "autoload-size". This audit has no findings, so leave explanations empty.`)
	_, err = tool.Execute(t.Context(), json.RawMessage(`{"summary":"Nothing to explain."}`))
	require.NoError(t, err)
}

func TestSubmitKeepsTheFirstAcceptedReport(t *testing.T) {
	tool := newSubmitTool(twoFindings)

	_, err := tool.Execute(t.Context(), json.RawMessage(`{"summary":"First."}`))
	require.NoError(t, err)
	for _, later := range []string{`{"summary":"Second."}`, `{"summary":""}`} {
		res, err := tool.Execute(t.Context(), json.RawMessage(later))
		require.EqualError(t, err, "A report was already submitted in this run, so this one was not used.", later)
		assert.Equal(t, domain.KindFailed, domain.KindOf(err))
		assert.False(t, res.Done)
	}

	sub, accepted := tool.result()
	assert.True(t, accepted)
	assert.Equal(t, "First.", sub.Summary, "a later report doesn't replace the accepted one")
}

func TestSubmitCapsTheIDItEchoes(t *testing.T) {
	id := strings.Repeat("x", 5000)

	_, err := newSubmitTool(twoFindings).Execute(t.Context(), json.RawMessage(
		`{"summary":"s","explanations":[{"finding_id":"`+id+`","cause":"c","recommendation":""}]}`))

	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown finding_id "`+strings.Repeat("x", maxFindingIDChars-1)+`…"`)
	assert.Less(t, len(err.Error()), 500)
}

func TestSubmitSanitizesTheReport(t *testing.T) {
	tool := newSubmitTool(twoFindings)
	leak := "\x1b[31mpassword=" + secret + " jane@example.com"

	params, err := json.Marshal(map[string]any{
		"summary":      leak,
		"explanations": []map[string]string{{"finding_id": "autoload-size", "cause": leak, "recommendation": leak}},
		"observations": []map[string]string{{"title": leak, "detail": leak, "evidence": leak}},
	})
	require.NoError(t, err)

	res, err := tool.Execute(t.Context(), params)

	require.NoError(t, err)
	assert.Equal(t, "1 explanation, 1 observation", res.Summary)
	sub, _ := tool.result()
	const masked = "password=[redacted] [email]"
	assert.Equal(t, submission{
		Summary:      masked,
		Explanations: []domain.Explanation{{FindingID: "autoload-size", Cause: masked, Recommendation: masked}},
		Observations: []domain.Observation{{Title: masked, Detail: masked, Evidence: masked}},
	}, sub)
}

func TestSubmitIsNotASiteTool(t *testing.T) {
	rec := newRecorder()
	tool := rec.wrap(newSubmitTool(twoFindings))

	_, err := tool.Execute(t.Context(), json.RawMessage(`{"summary":"s","explanations":[{"finding_id":"x","cause":"c","recommendation":""}]}`))
	require.Error(t, err)
	_, err = tool.Execute(t.Context(), json.RawMessage(`not json`))
	require.Error(t, err)

	assert.Empty(t, rec.facts.Missing, "it reads nothing, so no fact can fail")
	assert.Equal(t, domain.PermissionReadOnly, tool.Permission())
}

func TestSubmitSchema(t *testing.T) {
	tool := newSubmitTool(nil)
	var schema map[string]any
	require.NoError(t, json.Unmarshal(tool.Schema(), &schema))

	assert.Equal(t, []any{"summary"}, schema["required"])
	assert.Equal(t, false, schema["additionalProperties"])
	props := schema["properties"].(map[string]any)
	assert.Len(t, props, 3)
	assert.NotContains(t, string(tool.Schema()), "severity", "the report has no severity to set")
	for _, list := range []string{"explanations", "observations"} {
		items := props[list].(map[string]any)["items"].(map[string]any)
		assert.Equal(t, false, items["additionalProperties"], list)
		assert.Len(t, items["required"], len(items["properties"].(map[string]any)), "%s: every field is required", list)
	}
}
