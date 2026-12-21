package domain

import "errors"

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

// ToolError is a tool failure with a kind the model can act on.
type ToolError struct {
	Kind    ErrorKind
	Message string
	Err     error
}

// Error implements error. It includes the wrapped error when there is one.
func (e *ToolError) Error() string {
	if e.Err == nil {
		return e.Message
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
