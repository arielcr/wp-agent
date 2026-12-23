package domain

import "time"

// Skipped is a rule that was not evaluated because facts were missing.
type Skipped struct {
	RuleID  string        `json:"rule_id"`
	Missing []MissingFact `json:"missing"`
}

// Usage counts model tokens.
type Usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

// Billable returns the tokens counted against the token budget.
func (u Usage) Billable() int64 { return u.Input + u.Output + u.CacheWrite }

// MinTokenBudget is the least of the token budget that a model call needs: the
// smallest output cap a call is made with. With less of the budget left, the
// model couldn't even finish a short report, so the loop makes no call, and
// the config refuses a smaller budget.
const MinTokenBudget = 1024

// Investigation describes how the model's investigation went.
type Investigation struct {
	// Status is "complete", "incomplete" or "skipped".
	Status     string   `json:"status"`
	Reason     string   `json:"reason,omitempty"`
	Iterations int      `json:"iterations"`
	Usage      Usage    `json:"usage"`
	Models     []string `json:"models,omitempty"`
}

// SiteRef identifies the audited site.
type SiteRef struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Outcomes of a mutating call.
const (
	ActionPerformed = "performed"
	ActionFailed    = "failed"
	ActionDenied    = "denied"
)

// MaxActionText caps, in characters, what the user reads about a call of a
// tool that can change the site: its description, in the question and in the
// report alike, so the report shows no more and no less than the user saw,
// and the reason of a call that failed or was denied, which can give the
// command to go back.
const MaxActionText = 1000

// Action is one call of a tool that can change the site, and what came of it,
// as the tool layer saw it: never as the model told it.
type Action struct {
	Tool string `json:"tool"`
	// Description is what the call would do, as the tool described it. It is
	// empty when the call was denied before the tool was asked.
	Description string `json:"description"`
	// Params are the parameters of the call, as compact JSON text.
	Params string `json:"params"`
	// Outcome is ActionPerformed, ActionFailed or ActionDenied.
	Outcome string `json:"outcome"`
	// Reason says why a call failed or was denied.
	Reason string `json:"reason"`
	// Summary is the tool's one line about a performed call.
	Summary string `json:"summary"`
}

// Report is the result of one audit or ask run.
type Report struct {
	Mode        string    `json:"mode"`
	Site        SiteRef   `json:"site"`
	GeneratedAt time.Time `json:"generated_at"`
	// Question is what the user asked, in an ask run. An audit has none.
	Question string `json:"question,omitempty"`
	// Checks is how many checks ran, out of PlannedChecks.
	Checks        int           `json:"checks"`
	PlannedChecks int           `json:"planned_checks"`
	Summary       string        `json:"summary"`
	Findings      []Finding     `json:"findings"`
	Explanations  []Explanation `json:"explanations"`
	Observations  []Observation `json:"observations"`
	NotEvaluated  []Skipped     `json:"not_evaluated"`
	Notices       []string      `json:"notices"`
	Investigation Investigation `json:"investigation"`
	// Actions are the calls of mutating tools, in order.
	Actions []Action `json:"actions"`
	// MutatingOffered is whether the run offered the model a mutating tool.
	// Only an ask with an approval mode other than read-only does.
	MutatingOffered bool `json:"mutating_offered"`
}
