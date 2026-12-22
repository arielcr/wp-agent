// Package anthropic is the Claude adapter behind agent.Model. It sends each
// turn through the beta Messages API of the official Go SDK, streams the
// answer and accumulates it with the SDK, so a long turn can't hit an HTTP
// timeout.
package anthropic

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/arielcr/wp-agent/internal/agent"
)

const (
	// DefaultModel is the model used when Config names none. An audit can use
	// up to 20 iterations and 200,000 tokens, so the default has to be
	// affordable to try.
	DefaultModel = "claude-sonnet-5-5"
	// DefaultEffort is the effort used when Config sets none. At medium,
	// claude-sonnet-5-5 tended to submit its report after one round of tools.
	DefaultEffort = "high"

	// maxTokens caps one answer, unless the request asks for less: the loop
	// gives what is left of the token budget. Streaming makes a large cap safe.
	maxTokens = 32000
	// maxRetries is how many times the SDK retries a 408, 409, 429 or 5xx
	// answer or a failed connection, with its own backoff and retry-after.
	maxRetries = 2
	// callTimeout bounds one call: every attempt and the whole stream. It goes
	// on the context, because the SDK's own limits don't cap a stream's total
	// length. The loop's timeout usually ends the run sooner.
	callTimeout = 10 * time.Minute
)

// Config configures a Model.
type Config struct {
	// Model is the model ID. Empty means DefaultModel.
	Model string
	// Effort is output_config.effort: low, medium, high, xhigh or max. Empty
	// means DefaultEffort.
	Effort string
	// Options go to the SDK client after the adapter's own, so they win. With
	// no credential among them, the SDK finds one itself: ANTHROPIC_API_KEY,
	// then the profile that `ant auth login` saved.
	Options []option.RequestOption
}

// Model is Claude behind agent.Model.
type Model struct {
	client  sdk.Client
	model   string
	effort  string
	timeout time.Duration
}

// New returns a Model. It sends nothing: the first request goes out in Next.
func New(cfg Config) *Model {
	opts := append([]option.RequestOption{option.WithMaxRetries(maxRetries)}, cfg.Options...)
	return &Model{
		client:  sdk.NewClient(opts...),
		model:   cmp.Or(cfg.Model, DefaultModel),
		effort:  cmp.Or(cfg.Effort, DefaultEffort),
		timeout: callTimeout,
	}
}

// Next implements agent.Model. It sends the request, waits for the whole
// answer and converts it. An answer that stopped for a reason the loop can't
// act on comes back as agent.StopInvalid, with its usage and without calls. A
// stream that ended early is an error, so its tool calls never run.
func (m *Model) Next(ctx context.Context, req agent.Request) (agent.Response, error) {
	params, err := m.params(req)
	if err != nil {
		return agent.Response{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	msg, err := m.stream(callCtx, params)
	if err != nil {
		return agent.Response{}, m.describe(ctx, callCtx, err)
	}
	return response(msg), nil
}

// stream sends the request and accumulates the events into one message.
func (m *Model) stream(ctx context.Context, params sdk.BetaMessageNewParams) (sdk.BetaMessage, error) {
	events := m.client.Beta.Messages.NewStreaming(ctx, params)
	defer func() { _ = events.Close() }()

	var msg sdk.BetaMessage
	stopped := false
	for events.Next() {
		event := events.Current()
		if err := msg.Accumulate(event); err != nil {
			return msg, fmt.Errorf("read the response stream: %w", err)
		}
		stopped = stopped || event.Type == "message_stop"
	}
	if err := events.Err(); err != nil {
		return msg, err
	}
	if !stopped {
		// The last block can be cut off, so nothing in it is safe to run.
		return msg, errors.New("the response stream ended early, before message_stop")
	}
	return msg, nil
}

// spendLimitCodes are the 429 error codes that mean the organization's
// spending is capped, which retrying won't change.
var spendLimitCodes = []sdk.ErrorCode{sdk.ErrorCodeEnforcedSpendLimitReached, sdk.ErrorCodeContractSpendLimitReached}

// describe turns a failed call into one plain line that says what to do.
// The cause stays in the chain for errors.Is and errors.As.
func (m *Model) describe(ctx, callCtx context.Context, err error) error {
	if ctx.Err() != nil {
		// The loop stopped the call, and its own context says why.
		return fmt.Errorf("anthropic: %w", err)
	}
	if errors.Is(err, context.DeadlineExceeded) && callCtx.Err() != nil {
		return fmt.Errorf("anthropic: no complete answer within %s: %w", m.timeout, context.DeadlineExceeded)
	}
	var apiErr *sdk.Error
	if !errors.As(err, &apiErr) {
		return fmt.Errorf("anthropic: %w", err)
	}

	errType := string(apiErr.Type())
	code := statusCode(apiErr)
	var msg string
	switch {
	case apiErr.StatusCode == http.StatusUnauthorized || errType == "authentication_error":
		msg = fmt.Sprintf("the API didn't accept the credentials%s. Set ANTHROPIC_API_KEY, or sign in with `ant auth login`", code)
	case apiErr.StatusCode == http.StatusPaymentRequired || errType == "billing_error":
		msg = fmt.Sprintf("the API refused the request for a billing problem%s. Check the organization's payment details in the Claude Console", code)
	case strings.Contains(strings.ToLower(apiErr.Message), "credit balance"):
		// A 400 with no error code: the message is the only sign.
		msg = fmt.Sprintf("the organization has no API credit left%s. Buy credits under Billing in the Claude Console", code)
	case apiErr.StatusCode == http.StatusTooManyRequests && slices.Contains(spendLimitCodes, apiErr.ErrorCode()):
		msg = fmt.Sprintf("the organization reached its API usage limit%s. It lasts until access resumes: see Limits in the Claude Console", code)
	case apiErr.StatusCode == http.StatusTooManyRequests || errType == "rate_limit_error":
		msg = fmt.Sprintf("the API rate limit was reached and the retries didn't help%s. Wait a minute and try again", code)
	case errType == "overloaded_error":
		msg = fmt.Sprintf("the API is overloaded%s. Try again later", code)
	case apiErr.Message != "":
		msg = fmt.Sprintf("the API returned an error%s: %s", code, apiErr.Message)
	default:
		msg = "the API returned an error" + code
	}
	if apiErr.RequestID != "" {
		msg += " (request " + apiErr.RequestID + ")"
	}
	return &plainError{msg: "anthropic: " + msg, cause: err}
}

// statusCode renders the HTTP status and the error type, such as
// " (429 rate_limit_error)". An error inside a stream came with a 200, which
// says nothing, so it shows only the type.
func statusCode(e *sdk.Error) string {
	parts := make([]string, 0, 2)
	if e.StatusCode >= http.StatusBadRequest {
		parts = append(parts, fmt.Sprint(e.StatusCode))
	}
	if t := string(e.Type()); t != "" {
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, " ") + ")"
}

// plainError is an API error worded for the user. The SDK's own text can span
// several lines with details and paths; this keeps one line and the cause.
type plainError struct {
	msg   string
	cause error
}

func (e *plainError) Error() string { return e.msg }

func (e *plainError) Unwrap() error { return e.cause }
