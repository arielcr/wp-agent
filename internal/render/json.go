package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// SchemaVersion is the version of the JSON report and error documents. New
// fields may be added within a version. Removing or renaming a field, or
// changing what one means, raises it. docs/json-output.md describes version 1.
const SchemaVersion = 1

// The types below are the JSON contract. They are separate from the domain
// types so that a change to those can't change the output by accident. Every
// list is made non-nil before writing, so it is [] and never null.

type jsonReport struct {
	SchemaVersion int      `json:"schema_version"`
	Mode          string   `json:"mode"`
	Site          jsonSite `json:"site"`
	GeneratedAt   string   `json:"generated_at"`
	Question      string   `json:"question"`
	Checks        int      `json:"checks"`
	PlannedChecks int      `json:"planned_checks"`
	Summary       string   `json:"summary"`
	// MutatingOffered and Actions come after the summary, as the Changes
	// section comes after the answer.
	MutatingOffered bool               `json:"mutating_offered"`
	Actions         []jsonAction       `json:"actions"`
	Findings        []jsonFinding      `json:"findings"`
	Explanations    []jsonExplanation  `json:"explanations"`
	Observations    []jsonObservation  `json:"observations"`
	NotEvaluated    []jsonNotEvaluated `json:"not_evaluated"`
	Notices         []string           `json:"notices"`
	Investigation   jsonInvestigation  `json:"investigation"`
}

type jsonSite struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type jsonAction struct {
	Tool        string `json:"tool"`
	Description string `json:"description"`
	Params      string `json:"params"`
	Outcome     string `json:"outcome"`
	Reason      string `json:"reason"`
	Summary     string `json:"summary"`
}

type jsonFinding struct {
	ID             string          `json:"id"`
	RuleID         string          `json:"rule_id"`
	Severity       domain.Severity `json:"severity"`
	Title          string          `json:"title"`
	Detail         string          `json:"detail"`
	Recommendation string          `json:"recommendation"`
}

type jsonExplanation struct {
	FindingID      string `json:"finding_id"`
	Cause          string `json:"cause"`
	Recommendation string `json:"recommendation"`
}

type jsonObservation struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Evidence string `json:"evidence"`
}

type jsonNotEvaluated struct {
	RuleID  string        `json:"rule_id"`
	Missing []jsonMissing `json:"missing"`
}

type jsonMissing struct {
	Kind   string `json:"kind"`
	Failed bool   `json:"failed"`
	Reason string `json:"reason"`
	Tool   string `json:"tool"`
}

type jsonInvestigation struct {
	Status     string    `json:"status"`
	Reason     string    `json:"reason"`
	Iterations int       `json:"iterations"`
	Models     []string  `json:"models"`
	Usage      jsonUsage `json:"usage"`
}

type jsonUsage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

type jsonError struct {
	SchemaVersion int         `json:"schema_version"`
	Error         jsonErrBody `json:"error"`
	ExitCode      int         `json:"exit_code"`
}

type jsonErrBody struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// JSON writes the report as the JSON document of schema version 1, in the
// order of the text report. Like Text, it expects sanitized texts: the model's
// own go in their own fields (summary, explanations, observations,
// investigation) and never into a finding. actions holds every call of a
// mutating tool, as the tool layer recorded it, and is [] in an audit.
// mutating_offered says whether the run offered the model a mutating tool. The document is written with one
// call, so a failed write leaves no half of a second document behind.
func JSON(w io.Writer, r domain.Report) error {
	doc := jsonReport{
		SchemaVersion:   SchemaVersion,
		Mode:            r.Mode,
		Site:            jsonSite(r.Site),
		GeneratedAt:     r.GeneratedAt.UTC().Format(time.RFC3339),
		Question:        r.Question,
		Checks:          r.Checks,
		PlannedChecks:   r.PlannedChecks,
		Summary:         r.Summary,
		MutatingOffered: r.MutatingOffered,
		Actions:         make([]jsonAction, 0, len(r.Actions)),
		Findings:        make([]jsonFinding, 0, len(r.Findings)),
		Explanations:    make([]jsonExplanation, 0, len(r.Explanations)),
		Observations:    make([]jsonObservation, 0, len(r.Observations)),
		NotEvaluated:    make([]jsonNotEvaluated, 0, len(r.NotEvaluated)),
		Notices:         append([]string{}, r.Notices...),
		Investigation: jsonInvestigation{
			Status:     r.Investigation.Status,
			Reason:     r.Investigation.Reason,
			Iterations: r.Investigation.Iterations,
			Models:     append([]string{}, r.Investigation.Models...),
			Usage:      jsonUsage(r.Investigation.Usage),
		},
	}
	for _, a := range r.Actions {
		doc.Actions = append(doc.Actions, jsonAction(a))
	}
	for _, f := range r.Findings {
		doc.Findings = append(doc.Findings, jsonFinding{
			ID: f.ID, RuleID: f.RuleID, Severity: f.Severity, Title: f.Title, Detail: f.Detail, Recommendation: f.Recommendation,
		})
	}
	for _, e := range r.Explanations {
		doc.Explanations = append(doc.Explanations, jsonExplanation(e))
	}
	for _, o := range r.Observations {
		doc.Observations = append(doc.Observations, jsonObservation(o))
	}
	for _, s := range r.NotEvaluated {
		n := jsonNotEvaluated{RuleID: s.RuleID, Missing: make([]jsonMissing, 0, len(s.Missing))}
		for _, m := range s.Missing {
			n.Missing = append(n.Missing, jsonMissing{Kind: string(m.Kind), Failed: m.Failed, Reason: m.Reason, Tool: m.Tool})
		}
		doc.NotEvaluated = append(doc.NotEvaluated, n)
	}
	return writeJSON(w, doc)
}

// JSONError writes the document of a run that ended without a report: why, in
// words (sanitized, because it can quote what a host said), what kind of
// failure it was, and the exit code the program ends with.
func JSONError(w io.Writer, kind, message string, exitCode int) error {
	return writeJSON(w, jsonError{
		SchemaVersion: SchemaVersion,
		Error:         jsonErrBody{Kind: kind, Message: sanitize.KeepHosts(message)},
		ExitCode:      exitCode,
	})
}

func writeJSON(w io.Writer, doc any) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("encode the JSON document: %w", err)
	}
	if _, err := w.Write(b.Bytes()); err != nil {
		return fmt.Errorf("write the JSON document: %w", err)
	}
	return nil
}
