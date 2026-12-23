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
}
