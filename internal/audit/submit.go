package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/tools"
)

// Limits of a report, in characters. Strict tool use doesn't enforce length
// keywords, so the schema states them and Execute checks them.
const (
	maxSummaryChars  = 2000
	maxCauseChars    = 1000
	maxAdviceChars   = 1000
	maxTitleChars    = 200
	maxDetailChars   = 1000
	maxEvidenceChars = 500
	maxObservations  = 10
	// maxFindingIDChars caps a finding_id that an error repeats back.
	maxFindingIDChars = 200
)

// submission is the model's report.
type submission struct {
	Summary      string
	Explanations []domain.Explanation
	Observations []domain.Observation
}

// submitTool is submit_report, the tool that ends the investigation with the
// model's report. It is not a site tool: it reads nothing and gathers no
// facts, so it needs no context and works after the run's time is up.
//
// The report has no severity. Findings and their severities come from the
// rules alone, and a field the schema doesn't name is refused.
type submitTool struct {
	// ids are the IDs of the audit's findings, in the report's order.
	ids []string
	// accepted is the first report that passed the checks: it ends the run,
	// and a later one in the same turn is refused. partial is the valid part
	// of the last one that didn't pass, kept in case no valid report follows
	// before the run ends.
	accepted, partial *submission
	// ask is true in an ask: the summary is the answer, and the IDs come from
	// the announcements in tool results.
	ask bool
}

func newSubmitTool(findings []domain.Finding) *submitTool {
	ids := make([]string, len(findings))
	for i, f := range findings {
		ids[i] = f.ID
	}
	return &submitTool{ids: ids}
}

// newAskSubmitTool is the submit_report of an ask. It has no findings at first:
// they are announced, and added, while the run goes on.
func newAskSubmitTool() *submitTool { return &submitTool{ask: true} }

// add makes more finding IDs valid. In ask, findings appear while the run goes
// on, and a report may only name those the model has been shown.
func (t *submitTool) add(ids ...string) { t.ids = append(t.ids, ids...) }

func (*submitTool) Name() string { return "submit_report" }

func (t *submitTool) Description() string {
	if t.ask {
		return "Submit your answer and end the run. Call it once, when you have what you need to answer the question, " +
			"or at once when a tool result ends with the last-step notice. " +
			"The summary is the answer to the user's question, with its evidence. " +
			"Add the cause of each announced finding you investigated, by its ID, " +
			"and observations about problems that no finding covers, each with its evidence. " +
			"The report has no severity: the rules set every severity, and a field the schema doesn't name is refused. " +
			"A report with a mistake comes back as an error that says what to fix."
	}
	return "Submit your report and end the investigation. Call it once, when you have investigated the findings, " +
		"or at once when a tool result ends with the last-step notice. " +
		"Give a short summary, the cause of each finding you investigated, by its ID, " +
		"and observations about problems that no finding covers, each with its evidence. " +
		"The report has no severity: the rules set every severity and the exit code, and a field the schema doesn't name is refused. " +
		"A report with a mistake comes back as an error that says what to fix."
}

func (t *submitTool) Schema() json.RawMessage {
	if t.ask {
		return json.RawMessage(askSchema)
	}
	return json.RawMessage(auditSchema)
}

// askSchema is the schema of an ask's submit_report: the audit's, with three
// descriptions that fit an answer.
var askSchema = strings.NewReplacer(
	"Your overall reading of the site in a few sentences: what matters most, and why. Up to 2,000 characters.",
	"The answer to the user's question, with the evidence for it: which tool showed what. Up to 2,000 characters.",
	"The ID of the finding, exactly as the first message gives it.",
	"The ID of the finding, exactly as the tool result that announced it gives it.",
	"The cause of each finding you investigated, at most one entry per finding. Leave out a finding you couldn't explain.",
	"The cause of each announced finding you investigated, at most one entry per finding. Leave out a finding you couldn't explain.",
).Replace(auditSchema)

const auditSchema = `{
  "type": "object",
  "properties": {
    "summary": {
      "type": "string",
      "description": "Your overall reading of the site in a few sentences: what matters most, and why. Up to 2,000 characters."
    },
    "explanations": {
      "type": "array",
      "description": "The cause of each finding you investigated, at most one entry per finding. Leave out a finding you couldn't explain.",
      "items": {
        "type": "object",
        "properties": {
          "finding_id": {
            "type": "string",
            "description": "The ID of the finding, exactly as the first message gives it."
          },
          "cause": {
            "type": "string",
            "description": "Why the finding happened, and what showed you: which tool, and what it returned. Up to 1,000 characters."
          },
          "recommendation": {
            "type": "string",
            "description": "What to do about the cause. An empty string when the finding's own next step is enough. Up to 1,000 characters."
          }
        },
        "required": ["finding_id", "cause", "recommendation"],
        "additionalProperties": false
      }
    },
    "observations": {
      "type": "array",
      "description": "Problems you noticed that no finding covers, at most 10. Leave it out or empty when there are none.",
      "items": {
        "type": "object",
        "properties": {
          "title": {
            "type": "string",
            "description": "The problem in one line, up to 200 characters."
          },
          "detail": {
            "type": "string",
            "description": "What it means for the site, or an empty string. Up to 1,000 characters."
          },
          "evidence": {
            "type": "string",
            "description": "What you saw and with which tool, such as: find_in_code found no use of acme_cache_. Up to 500 characters."
          }
        },
        "required": ["title", "detail", "evidence"],
        "additionalProperties": false
      }
    }
  },
  "required": ["summary"],
  "additionalProperties": false
}`

func (*submitTool) Permission() domain.Permission { return domain.PermissionReadOnly }

type submitParams struct {
	Summary      string              `json:"summary"`
	Explanations []explanationParams `json:"explanations"`
	Observations []observationParams `json:"observations"`
}

type explanationParams struct {
	FindingID      string `json:"finding_id"`
	Cause          string `json:"cause"`
	Recommendation string `json:"recommendation"`
}

type observationParams struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Evidence string `json:"evidence"`
}

// Execute implements agent.Tool. It ignores ctx: the report must get through
// even when an earlier call of the same turn used up the time for tools.
func (t *submitTool) Execute(_ context.Context, raw json.RawMessage) (agent.Result, error) {
	if t.accepted != nil {
		return agent.Result{}, &domain.ToolError{
			Kind: domain.KindFailed, Message: "A report was already submitted in this run, so this one was not used.",
		}
	}
	p, err := tools.DecodeParams[submitParams](raw)
	if err != nil {
		return agent.Result{}, err
	}
	sub, problems := t.check(p)
	if len(problems) > 0 {
		t.partial = &sub
		return agent.Result{}, &domain.ToolError{Kind: domain.KindInvalidParams, Message: t.rejection(problems)}
	}
	t.accepted = &sub
	return agent.Result{
		Content: "Report received. The investigation is over.",
		Summary: format.Count(len(sub.Explanations), "explanation") + ", " + format.Count(len(sub.Observations), "observation"),
		Done:    true,
	}, nil
}

// result returns the accepted report, and true. Without one, it returns the
// valid part of the last report that was refused, which can be empty.
func (t *submitTool) result() (submission, bool) {
	switch {
	case t.accepted != nil:
		return *t.accepted, true
	case t.partial != nil:
		return *t.partial, false
	}
	return submission{}, false
}

// check returns the valid part of a report, sanitized, and what is wrong with
// the rest.
func (t *submitTool) check(p submitParams) (submission, []string) {
	var sub submission
	var problems []string
	summary, problem := field("summary", p.Summary, maxSummaryChars, true)
	if problem == "" {
		sub.Summary = summary
	} else {
		problems = append(problems, problem)
	}

	explained := map[string]bool{}
	for i, e := range p.Explanations {
		at := fmt.Sprintf("explanations[%d]: ", i)
		cause, causeProblem := field("cause", e.Cause, maxCauseChars, true)
		advice, adviceProblem := field("recommendation", e.Recommendation, maxAdviceChars, false)
		switch {
		case !slices.Contains(t.ids, e.FindingID):
			problems = append(problems, at+fmt.Sprintf("unknown finding_id %q", sanitize.Cut(e.FindingID, maxFindingIDChars)))
		case explained[e.FindingID]:
			problems = append(problems, at+fmt.Sprintf("%q already has an explanation", e.FindingID))
		case causeProblem != "":
			problems = append(problems, at+causeProblem)
		case adviceProblem != "":
			problems = append(problems, at+adviceProblem)
		default:
			explained[e.FindingID] = true
			sub.Explanations = append(sub.Explanations, domain.Explanation{FindingID: e.FindingID, Cause: cause, Recommendation: advice})
		}
	}

	if n := len(p.Observations); n > maxObservations {
		problems = append(problems, fmt.Sprintf("there are %d observations, over the limit of %d", n, maxObservations))
	}
	for i, o := range p.Observations {
		if len(sub.Observations) == maxObservations {
			break
		}
		obs, problem := observation(o)
		if problem != "" {
			problems = append(problems, fmt.Sprintf("observations[%d]: %s", i, problem))
			continue
		}
		sub.Observations = append(sub.Observations, obs)
	}
	return sub, problems
}

// observation returns o, sanitized, or what is wrong with it.
func observation(o observationParams) (domain.Observation, string) {
	title, problem := field("title", o.Title, maxTitleChars, true)
	if problem != "" {
		return domain.Observation{}, problem
	}
	detail, problem := field("detail", o.Detail, maxDetailChars, false)
	if problem != "" {
		return domain.Observation{}, problem
	}
	evidence, problem := field("evidence", o.Evidence, maxEvidenceChars, true)
	if problem != "" {
		return domain.Observation{}, problem
	}
	return domain.Observation{Title: title, Detail: detail, Evidence: evidence}, ""
}

// field returns a text of the report sanitized and trimmed, or what is wrong
// with it. The model only reads sanitized text, but its report goes to the
// user, so it is sanitized like everything else that does. The checks come
// last, so a text of invisible characters counts as empty.
func field(name, value string, maxChars int, required bool) (string, string) {
	value = strings.TrimSpace(sanitize.Text(value))
	switch n := utf8.RuneCountInString(value); {
	case required && n == 0:
		return "", name + " must not be empty"
	case n > maxChars:
		return "", fmt.Sprintf("%s has %d characters, over the limit of %d", name, n, maxChars)
	}
	return value, ""
}

// rejection is the error message of a report that was refused: everything that
// is wrong with it, the IDs it may use, and what happens next.
func (t *submitTool) rejection(problems []string) string {
	ids := "This audit has no findings, so leave explanations empty."
	if t.ask {
		ids = "No findings have been announced in this run yet, so leave explanations empty."
	}
	if len(t.ids) > 0 {
		ids = "The finding IDs of this audit are: " + strings.Join(t.ids, ", ") + "."
		if t.ask {
			ids = "The IDs of the findings announced so far are: " + strings.Join(t.ids, ", ") + "."
		}
	}
	return "The report was not accepted: " + strings.Join(problems, "; ") + ". " + ids +
		" Fix the report and call submit_report again. Until then, its valid parts are kept in case the run ends."
}
