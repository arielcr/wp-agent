package domain

import (
	"errors"
	"strings"
)

// ErrorKind classifies a tool failure so the model can react to it.
type ErrorKind string

// Kinds of tool failure.
const (
	KindInvalidParams  ErrorKind = "invalid_params"
	KindUnknownTool    ErrorKind = "unknown_tool"
	KindTimeout        ErrorKind = "timeout"
	KindKilledByHost   ErrorKind = "killed_by_host"
	KindConnectionLost ErrorKind = "connection_lost"
	KindSiteFatal      ErrorKind = "site_fatal"
	KindDenied         ErrorKind = "denied"
	KindFailed         ErrorKind = "failed"
)

// ErrOutputLimit is in the chain of the error of a command that was stopped
// because its output passed the limit. The error is also a *ToolError of kind
// failed, so the model sees its message.
var ErrOutputLimit = errors.New("output limit exceeded")

// ToolError is a tool failure with a kind the model can act on.
type ToolError struct {
	Kind    ErrorKind
	Message string
	Err     error
	// NothingRan is true when a tool that changes the site failed before it
	// changed anything, whatever the kind: a lost connection keeps its kind,
	// which ends the run. The report records such a call as denied.
	NothingRan bool
}

// Error implements error. It includes the wrapped error when there is one:
// after a colon, or as a sentence of its own when Message ends with a period.
func (e *ToolError) Error() string {
	switch {
	case e.Err == nil:
		return e.Message
	case strings.HasSuffix(e.Message, "."):
		return e.Message + " " + e.Err.Error()
	}
	return e.Message + ": " + e.Err.Error()
}

// Unwrap returns the wrapped error.
func (e *ToolError) Unwrap() error { return e.Err }

// KindOf returns the kind of the first ToolError in err's chain, KindFailed
// for any other error, and an empty kind for nil.
func KindOf(err error) ErrorKind {
	if err == nil {
		return ""
	}
	var te *ToolError
	if errors.As(err, &te) {
		return te.Kind
	}
	return KindFailed
}
