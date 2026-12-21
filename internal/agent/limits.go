package agent

import (
	"context"
	"errors"
	"time"
)

// lastStepNotice is appended to the last tool result before the final model
// call, so the model can submit what it learned before it is cut off.
const lastStepNotice = "This is your last step. Submit your report now."

// Reasons a run ends without finishing normally.
const (
	reasonIterations  = "iteration limit"
	reasonTokens      = "token budget"
	reasonTimeout     = "timeout"
	reasonInterrupted = "interrupted"
	reasonRefused     = "model refused"
	reasonOutputLimit = "output limit"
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

// nextCall decides whether another model call is allowed, and marks the run as
// final when it must be the last one. A final call is always allowed once
// announced, even if usage has jumped past the budget since.
func (l *Loop) nextCall(r *run) callVerdict {
	if r.final {
		return callVerdict{reason: r.finalReason}
	}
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
	r.final, r.finalReason = true, reason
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

// stopReason returns the reason a model stop ends the run, or an empty string
// when the stop is an ordinary one.
func stopReason(s StopReason) string {
	switch s {
	case StopRefusal:
		return reasonRefused
	case StopMaxTokens:
		return reasonOutputLimit
	default:
		return ""
	}
}
