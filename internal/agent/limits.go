package agent

import (
	"context"
	"errors"
	"time"
)

// LastStepNotice is appended to the last tool result before the final model
// call, so the model can submit what it learned before it is cut off. It is
// the only instruction a tool result ever carries, so a system prompt can quote
// it.
const LastStepNotice = "This is your last step. Submit your report now."

// Reasons a run ends without finishing normally.
const (
	reasonIterations  = "iteration limit"
	reasonTokens      = "token budget"
	reasonTimeout     = "timeout"
	reasonInterrupted = "interrupted"
	reasonRefused     = "model refused"
	reasonOutputLimit = "output limit"
	reasonInvalid     = "unusable model answer"
	reasonConnLost    = "connection lost"
	reasonModelError  = "model error: "
)

// warnTokenPercent is the share of the token budget after which the next model
// call is the last one. warnTimeoutPercent is the share of the timeout kept
// for the last call: tools stop that early, and the next call is the last one
// once this much or less remains.
const (
	warnTokenPercent   = 90
	warnTimeoutPercent = 10
)

// callVerdict says what the limits allow for the next model call.
type callVerdict struct {
	// allowed is false when the run has to end now.
	allowed bool
	// last is true when the next call must be the last one.
	last bool
	// reason names the limit that applies, when allowed is false or last is true.
	reason string
}

// checkLimits decides whether another model call is allowed and whether it
// must be the last one. It only reads the run, and applies to a run that is
// not final yet: once a last call has been announced it is always allowed, even
// if usage has jumped past the budget since, and the caller handles that.
func (l *Loop) checkLimits(r *run) callVerdict {
	lim := l.cfg.Limits
	if lim.MaxIterations > 0 && r.out.Iterations >= lim.MaxIterations {
		return callVerdict{reason: reasonIterations}
	}

	var reason string
	switch {
	case lim.MaxIterations > 0 && r.out.Iterations+1 >= lim.MaxIterations:
		reason = reasonIterations
	case lim.MaxTokens > 0 && r.out.Usage.Billable()*100 >= lim.MaxTokens*warnTokenPercent:
		reason = reasonTokens
	case lim.Timeout > 0 && (lim.Timeout-time.Since(r.start))*100 <= lim.Timeout*warnTimeoutPercent:
		reason = reasonTimeout
	}
	if reason == "" {
		return callVerdict{allowed: true}
	}
	return callVerdict{allowed: true, last: true, reason: reason}
}

// interruption returns the reason the run must stop because ctx is done, or
// an empty string while it is still live.
func interruption(ctx context.Context) string {
	err := ctx.Err()
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return reasonTimeout
	default:
		return reasonInterrupted
	}
}

// modelErrorReason explains a failed model call. An error caused by the
// context is an interruption, not a model error.
func modelErrorReason(ctx context.Context, err error) string {
	if reason := interruption(ctx); reason != "" {
		return reason
	}
	return reasonModelError + err.Error()
}

// endingStop returns the reason a model stop ends the run, or an empty string
// when the stop is an ordinary one.
func endingStop(s StopReason) string {
	switch s {
	case StopRefusal:
		return reasonRefused
	case StopMaxTokens:
		return reasonOutputLimit
	case StopInvalid:
		return reasonInvalid
	default:
		return ""
	}
}
