// Package domain holds the vocabulary shared by every other package: facts,
// findings, reports and errors. It imports nothing else from this project.
package domain

import "fmt"

// Severity ranks a finding. Only rules assign it; the model never does.
type Severity int

// Severity levels, from least to most urgent.
const (
	SeverityInfo Severity = iota + 1
	SeverityWarning
	SeverityCritical
)

// String returns the text form of s, or "unknown" for an invalid value.
func (s Severity) String() string {
	switch s {
	case SeverityInfo:
		return "info"
	case SeverityWarning:
		return "warning"
	case SeverityCritical:
		return "critical"
	default:
		return "unknown"
	}
}

// MarshalText implements encoding.TextMarshaler so JSON uses the text form.
func (s Severity) MarshalText() ([]byte, error) {
	if s.String() == "unknown" {
		return nil, fmt.Errorf("invalid severity %d", int(s))
	}
	return []byte(s.String()), nil
}

// ParseSeverity converts "info", "warning" or "critical" to a Severity.
func ParseSeverity(s string) (Severity, error) {
	switch s {
	case "info":
		return SeverityInfo, nil
	case "warning":
		return SeverityWarning, nil
	case "critical":
		return SeverityCritical, nil
	default:
		return 0, fmt.Errorf("unknown severity %q (want info, warning or critical)", s)
	}
}

// Finding is a problem reported by a rule.
type Finding struct {
	ID             string   `json:"id"`
	RuleID         string   `json:"rule_id"`
	Title          string   `json:"title"`
	Detail         string   `json:"detail"`
	Recommendation string   `json:"recommendation"`
	Severity       Severity `json:"severity"`
}

// Explanation is the model's account of the cause of one finding.
type Explanation struct {
	FindingID      string `json:"finding_id"`
	Cause          string `json:"cause"`
	Recommendation string `json:"recommendation"`
}

// Observation is something the model noticed that no rule covers. It never
// affects severity or the exit code.
type Observation struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Evidence string `json:"evidence"`
}
