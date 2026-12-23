// Package agent runs a model with tools in a loop. It knows nothing about
// WordPress, SSH or any model provider: those arrive through the Model and
// Tool interfaces.
package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Model is one conversation turn with a language model.
type Model interface {
	Next(ctx context.Context, req Request) (Response, error)
}

// Tool is something the model can call.
//
// A mutating tool may also have the method
//
//	Describe(ctx context.Context, params json.RawMessage) (string, error)
//
// which says what a call would do, such as the versions of an update. The loop
// asks it before the approval, and its text is the Description of the Action
// the user approves. A Describe that fails, panics or says nothing denies the
// call. Without the method, the Description is the tool's own.
type Tool interface {
	Name() string
	Description() string
	// Schema is the JSON Schema of the tool's parameters.
	Schema() json.RawMessage
	Permission() domain.Permission
	// Execute runs the tool. Return a domain.ToolError when the model should
	// react to the kind of failure. A tool returns either a Result or an
	// error, never both: on an error the Result is ignored.
	Execute(ctx context.Context, params json.RawMessage) (Result, error)
}

// Confirmer asks the user to approve a mutating action. It returns true only
// when the user agreed. An error says why the user could not be asked, and
// becomes the reason the call is denied. It must return soon after ctx ends:
// whatever it answers then, the call is denied.
type Confirmer interface {
	Confirm(ctx context.Context, a Action) (bool, error)
}

// Action describes a mutating tool call waiting for approval. Its texts come
// from the tool and the model: a Confirmer cleans them before it shows them.
type Action struct {
	Tool string
	// Description says what the call would do: see Tool.
	Description string
	Params      json.RawMessage
}

// Result is what a tool returns.
type Result struct {
	// Content goes back to the model.
	Content string
	// Summary is one line for progress output.
	Summary string
	// Facts are the facts the tool gathered, if any.
	Facts domain.Facts
	// Warn marks a result that reports a problem although the tool worked,
	// such as a home page that doesn't answer. Progress output shows it.
	Warn bool
	// NotRun marks a result of a tool that checked nothing, because a flag
	// turned it off. Progress output shows it.
	NotRun bool
	// Done ends the run after the current turn.
	Done bool
}

// Role is the author of a message.
type Role string

// Message roles.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// ToolCall is a tool invocation requested by the model.
type ToolCall struct {
	ID     string
	Name   string
	Params json.RawMessage
}

// ToolResult answers one ToolCall.
type ToolResult struct {
	CallID  string
	Content string
	IsError bool
}

// Message is one entry of the conversation history.
type Message struct {
	Role    Role
	Text    string
	Calls   []ToolCall
	Results []ToolResult
	// Provider holds provider-specific data (for example thinking blocks)
	// that the loop passes back untouched.
	Provider any
}

// ToolSpec describes a tool to the model.
type ToolSpec struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// Request is what the loop sends to the model.
type Request struct {
	System   string
	Tools    []ToolSpec
	Messages []Message
	// MaxOutputTokens caps the answer's output tokens, thinking included: what
	// is left of the token budget. Zero means no cap from the loop. A model
	// adapter uses its own default when that is lower, or when this is zero.
	MaxOutputTokens int64
}

// StopReason says why the model stopped generating.
type StopReason string

// Stop reasons.
const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopRefusal   StopReason = "refusal"
	// StopInvalid is an answer that can't be used, such as one that stopped
	// for a reason the model adapter doesn't handle. It still counts towards
	// the usage, and its calls never run.
	StopInvalid StopReason = "invalid"
)

// Response is what the model returns.
type Response struct {
	Message Message
	Stop    StopReason
	// StopDetail is the provider's own stop reason when Stop is StopInvalid,
	// sanitized and short, for the reason the run gives.
	StopDetail string
	Usage      domain.Usage
	// Model is the name of the model that answered.
	Model string
}

// Limits bound a run. A zero field means no limit.
type Limits struct {
	MaxIterations int
	// MaxTokens is the token budget for billable usage: input, output and cache
	// writes. It is checked before every call, and a call may write only what
	// is left. Its new input is known only afterwards, so it can pass the
	// budget by that much.
	MaxTokens int64
	Timeout   time.Duration
}

// ToolEvent reports one finished tool call, failed or not.
type ToolEvent struct {
	Iteration int
	Name      string
	Params    json.RawMessage
	Summary   string
	// Warn and NotRun are the result's.
	Warn, NotRun bool
	Err          error
	Duration     time.Duration
	// Mutating is true for a call of a mutating tool that the run offers.
	Mutating bool
	// Description is what a mutating call would do, as the approval saw it:
	// empty when the approval stopped it before asking the tool.
	Description string
	// Denied is why a mutating call did nothing, for the user: the approval
	// stopped it, such as "the user declined it", the tool refused its
	// parameters ("invalid parameters: ..."), or the tool refused the call
	// itself. It is empty when the call ran, whether it worked or failed. Err
	// is the error the model got.
	Denied string
}

// Config configures a Loop.
type Config struct {
	Model Model
	Tools []Tool
	// Confirmer approves mutating calls when Approval is ApprovalConfirm. With
	// no Confirmer, those calls are denied.
	Confirmer Confirmer
	// Approval decides what happens to mutating tools: they are left out
	// (read-only), run after the user agrees (confirm) or run without asking
	// (auto). In every mode, a mutating call is denied once the run's context
	// has ended.
	Approval domain.Approval
	Limits   Limits
	// FinishPrompt is sent once, as a user message, if the model ends its turn
	// without a tool call. Empty means the run ends on that turn.
	FinishPrompt string
	// Logger receives debug logs. Nil discards them.
	Logger *slog.Logger
	// OnTool is called after every tool call. It may be nil.
	OnTool func(ToolEvent)
}

// Outcome is how a run ended.
type Outcome struct {
	// Done is true when a tool ended the run.
	Done bool
	// Text is the text the model gave when it ended its turn without a tool
	// call: its answer from before the finish prompt, or its reply to the
	// prompt when that answer was empty. It is kept even when the follow-up
	// call fails. When Done is true, the tool's submission wins and Text is
	// only a fallback.
	Text string
	// Reason explains why the run did not finish normally.
	Reason     string
	Iterations int
	Usage      domain.Usage
	// Models lists each model that answered, in order of first use.
	Models []string
}
