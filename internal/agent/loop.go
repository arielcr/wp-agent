package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
)

// Loop runs a model with tools until a tool is done or the model stops.
type Loop struct {
	cfg   Config
	log   *slog.Logger
	tools map[string]Tool
	specs []ToolSpec
}

// New validates cfg and returns a Loop. Every tool is validated, including
// those the approval mode leaves out.
func New(cfg Config) (*Loop, error) {
	if cfg.Model == nil {
		return nil, errors.New("agent: model is required")
	}
	if lim := cfg.Limits; lim.MaxIterations < 0 || lim.MaxTokens < 0 || lim.Timeout < 0 {
		return nil, fmt.Errorf("agent: limits must not be negative (MaxIterations %d, MaxTokens %d, Timeout %s)",
			lim.MaxIterations, lim.MaxTokens, lim.Timeout)
	}
	switch cfg.Approval {
	case domain.ApprovalReadOnly, domain.ApprovalConfirm, domain.ApprovalAuto:
	default:
		return nil, fmt.Errorf("agent: unknown approval %d", cfg.Approval)
	}
	l := &Loop{cfg: cfg, log: cfg.Logger, tools: make(map[string]Tool, len(cfg.Tools))}
	if l.log == nil {
		l.log = slog.New(slog.DiscardHandler)
	}
	seen := make(map[string]bool, len(cfg.Tools))
	for _, t := range cfg.Tools {
		name := t.Name()
		if seen[name] {
			return nil, fmt.Errorf("agent: duplicate tool %q", name)
		}
		seen[name] = true
		switch t.Permission() {
		case domain.PermissionReadOnly:
		case domain.PermissionMutating:
			if cfg.Approval == domain.ApprovalReadOnly {
				// Left out entirely, so a call to it is an unknown tool.
				continue
			}
		default:
			return nil, fmt.Errorf("agent: tool %q has an invalid permission %d", name, t.Permission())
		}
		l.tools[name] = t
		l.specs = append(l.specs, ToolSpec{Name: name, Description: t.Description(), Schema: t.Schema()})
	}
	// A stable order keeps the prompt cache prefix identical between runs.
	slices.SortFunc(l.specs, func(a, b ToolSpec) int { return cmp.Compare(a.Name, b.Name) })
	return l, nil
}

// run is the state of one Run call.
type run struct {
	system  string
	history []Message
	out     Outcome
	start   time.Time
	// toolDeadline is when tools stop being allowed to run while the run is not
	// final, so the last model call keeps its share of the timeout. It is zero
	// when there is no timeout.
	toolDeadline time.Time
	// finishSent is true once FinishPrompt has been appended.
	finishSent bool
	// final is true once the next model call has been announced as the last
	// one. finalReason is the limit that triggered it.
	final       bool
	finalReason string
}

// markFinal records that the next model call is the last one, and why.
func (r *run) markFinal(reason string) {
	r.final, r.finalReason = true, reason
}

// request builds a Request with its own copy of the history and the tool
// specs. A model that edits the slices it receives cannot change the loop's
// own history, which has to stay append-only.
func (r *run) request(specs []ToolSpec, maxOutput int64) Request {
	return Request{System: r.system, Tools: slices.Clone(specs), Messages: slices.Clone(r.history), MaxOutputTokens: maxOutput}
}

// record adds a model response to the outcome totals.
func (r *run) record(resp Response) {
	r.out.Iterations++
	r.out.Usage.Input += resp.Usage.Input
	r.out.Usage.Output += resp.Usage.Output
	r.out.Usage.CacheRead += resp.Usage.CacheRead
	r.out.Usage.CacheWrite += resp.Usage.CacheWrite
	if resp.Model != "" && !slices.Contains(r.out.Models, resp.Model) {
		r.out.Models = append(r.out.Models, resp.Model)
	}
}

// Run sends first as the opening user message and loops until a tool result
// is done, the model ends its turn or a limit is reached. It never fails
// because of a tool or model error: those end up in the Outcome.
func (l *Loop) Run(ctx context.Context, system, first string) Outcome {
	if timeout := l.cfg.Limits.Timeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	r := &run{system: system, history: []Message{{Role: RoleUser, Text: first}}, start: time.Now()}
	if timeout := l.cfg.Limits.Timeout; timeout > 0 {
		r.toolDeadline = r.start.Add(timeout * (100 - warnTimeoutPercent) / 100)
	}
	for {
		if reason := interruption(ctx); reason != "" {
			r.out.Reason = reason
			return r.out
		}
		// The budget is firm: no call once it is used up, and none may write
		// more than what is left of it.
		maxOutput, ok := l.outputCap(r)
		if !ok {
			r.out.Reason = reasonTokens
			return r.out
		}
		resp, err := l.cfg.Model.Next(ctx, r.request(l.specs, maxOutput))
		if err != nil {
			r.out.Reason = modelErrorReason(ctx, err)
			return r.out
		}
		r.record(resp)
		l.log.Debug("model turn", "iteration", r.out.Iterations, "model", resp.Model,
			"input_tokens", resp.Usage.Input, "output_tokens", resp.Usage.Output,
			"cache_read", resp.Usage.CacheRead, "cache_write", resp.Usage.CacheWrite)
		r.history = append(r.history, resp.Message)

		// A refused or truncated turn may hold partial calls: never run them.
		if reason := endingStop(resp, maxOutput); reason != "" {
			r.out.Reason = reason
			return r.out
		}
		var ended bool
		if len(resp.Message.Calls) == 0 {
			ended = l.endTurn(r, resp.Message.Text)
		} else {
			ended = l.toolTurn(ctx, r, resp.Message.Calls)
		}
		if ended {
			return r.out
		}
	}
}

// endTurn handles a model turn without tool calls. It reports whether the run
// ended. When it did not, the model has been asked once to finish.
func (l *Loop) endTurn(r *run, text string) bool {
	// Keep the answer in case the follow-up fails or comes back empty. A reply
	// to the finish prompt is usually a weaker copy of it, so it counts only
	// when there was no answer.
	if text != "" && (!r.finishSent || r.out.Text == "") {
		r.out.Text = text
	}
	if r.final {
		// This was the announced last call.
		r.out.Reason = r.finalReason
		return true
	}
	if l.cfg.FinishPrompt == "" || r.finishSent {
		// The model simply ended its turn.
		return true
	}
	verdict := l.checkLimits(r)
	if !verdict.allowed {
		r.out.Reason = verdict.reason
		return true
	}
	if verdict.last {
		r.markFinal(verdict.reason)
	}
	r.finishSent = true
	r.history = append(r.history, Message{Role: RoleUser, Text: l.cfg.FinishPrompt})
	return false
}

// toolTurn runs the calls of one turn and reports whether the run ended.
func (l *Loop) toolTurn(ctx context.Context, r *run, calls []ToolCall) bool {
	// While the run is not final, tools stop at the tool deadline so the last
	// model call keeps its share of the timeout. On the final turn they get
	// the run's own context.
	toolCtx := ctx
	if !r.final && !r.toolDeadline.IsZero() {
		var cancel context.CancelFunc
		toolCtx, cancel = context.WithDeadline(ctx, r.toolDeadline)
		defer cancel()
	}
	turn := l.runCalls(toolCtx, r.out.Iterations, r.final, calls)
	switch {
	case turn.done:
		r.out.Done = true
		return true
	case interruption(ctx) != "":
		r.out.Reason = interruption(ctx)
		return true
	case turn.connLost:
		r.out.Reason = reasonConnLost
		return true
	case r.final:
		// This was the announced last call and it did not submit.
		r.out.Reason = r.finalReason
		return true
	}
	verdict := l.checkLimits(r)
	if !verdict.allowed {
		r.out.Reason = verdict.reason
		return true
	}
	if verdict.last {
		r.markFinal(verdict.reason)
		// Part of the last result, so the history stays a plain
		// alternation of assistant and user messages.
		last := &turn.results[len(turn.results)-1]
		last.Content += "\n\n" + LastStepNotice
	}
	r.history = append(r.history, Message{Role: RoleUser, Results: turn.results})
	return false
}

// turnResult is the outcome of the calls of one model turn.
type turnResult struct {
	results []ToolResult
	// done is true when a call returned a done result.
	done bool
	// connLost is true when a call failed with a lost connection.
	connLost bool
}

// runCalls executes every call, one at a time, in order, with toolCtx, so each
// gets a result. When the run's time is up or it is interrupted partway, the
// rest still run with the ended context: a tool that honors it fails at once,
// and submit_report, which ignores it, can still end the run with its report.
// final is true on the turn after the last-step notice.
func (l *Loop) runCalls(toolCtx context.Context, iteration int, final bool, calls []ToolCall) turnResult {
	turn := turnResult{results: make([]ToolResult, 0, len(calls))}
	for _, call := range calls {
		c := l.runCall(toolCtx, iteration, final, call)
		turn.results = append(turn.results, c.result)
		turn.done = turn.done || c.done
		turn.connLost = turn.connLost || c.connLost
	}
	return turn
}

// callOutcome is what one executed call tells the loop.
type callOutcome struct {
	result ToolResult
	// done is true when the call succeeded and its result ends the run.
	done bool
	// connLost is true when the call failed with a lost connection.
	connLost bool
}

// runCall executes one call and reports it to the logger and OnTool.
func (l *Loop) runCall(ctx context.Context, iteration int, final bool, call ToolCall) callOutcome {
	params := call.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	event := ToolEvent{Iteration: iteration, Name: call.Name, Params: params}
	start := time.Now()
	res, err := l.execute(ctx, final, &event)
	elapsed := time.Since(start)

	out := ToolResult{CallID: call.ID, Content: res.Content}
	if err != nil {
		out.IsError = true
		out.Content = errorContent(err)
	}
	attrs := []any{
		"iteration", iteration, "tool", call.Name, "params", string(params),
		"duration", elapsed, "result_bytes", len(out.Content),
	}
	if event.Mutating {
		attrs = append(attrs, "mutating", true)
	}
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	l.log.Debug("tool call", attrs...)
	if l.cfg.OnTool != nil {
		event.Summary, event.Warn, event.NotRun = res.Summary, res.Warn, res.NotRun
		event.Err, event.Duration = err, elapsed
		l.cfg.OnTool(event)
	}
	return callOutcome{
		result:   out,
		done:     err == nil && res.Done,
		connLost: domain.KindOf(err) == domain.KindConnectionLost,
	}
}

// execute finds and runs the tool that e names, with e's parameters. A
// mutating tool runs only once approve allows it, and e records what the
// approval saw and, when the call did nothing, why. final is true on the turn
// after the last-step notice.
func (l *Loop) execute(ctx context.Context, final bool, e *ToolEvent) (Result, error) {
	tool, ok := l.tools[e.Name]
	if !ok {
		return Result{}, &domain.ToolError{Kind: domain.KindUnknownTool, Message: fmt.Sprintf("unknown tool %q", e.Name)}
	}
	if tool.Permission() != domain.PermissionMutating {
		return Execute(ctx, l.log, tool, e.Params)
	}
	e.Mutating = true
	var err error
	if e.Description, err = l.approve(ctx, final, tool, e.Params); err != nil {
		e.Denied = notRun(err)
		return Result{}, err
	}
	res, err := Execute(ctx, l.log, tool, e.Params)
	e.Denied = notRun(err)
	return res, err
}

// notRun says why a mutating call did nothing, from its error: the approval
// denied it, the tool refused its parameters, or the tool itself refused it,
// or an error of another kind, such as a lost connection, says that nothing
// ran. It is "" for a call that ran, whether it worked or failed: a failed one
// may have changed the site partway. A reason is never empty.
func notRun(err error) string {
	switch domain.KindOf(err) {
	case domain.KindDenied:
		return cmp.Or(strings.TrimPrefix(err.Error(), deniedPrefix), "it was not approved")
	case domain.KindInvalidParams:
		return "invalid parameters: " + err.Error()
	}
	var te *domain.ToolError
	if errors.As(err, &te) && te.NothingRan {
		return cmp.Or(strings.TrimPrefix(err.Error(), deniedPrefix), "it did not run")
	}
	return ""
}

// errorContent renders err as the compact JSON the model receives.
func errorContent(err error) string {
	var payload struct {
		Error struct {
			Kind    domain.ErrorKind `json:"kind"`
			Message string           `json:"message"`
		} `json:"error"`
	}
	payload.Error.Kind = domain.KindOf(err)
	payload.Error.Message = err.Error()

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if encErr := enc.Encode(payload); encErr != nil {
		return `{"error":{"kind":"failed","message":"error could not be encoded"}}`
	}
	return string(bytes.TrimSpace(buf.Bytes()))
}

// describer is the optional method of a tool that says what a call would do,
// for the approval and the report.
type describer interface {
	Describe(ctx context.Context, params json.RawMessage) (string, error)
}

// approve decides whether a mutating call may run, and returns what the call
// would do. It returns a denied error, saying why, unless the call may run.
//
// Once ctx has ended, every mutating call is denied, in every mode, auto
// included, and so is one on the final turn, after the last-step notice: the
// model must submit then, and the last call keeps what is left of the time.
// ctx is checked first, so nothing is asked of the tool or the user
// after Ctrl-C or the timeout, again right before the prompt, and again after
// the answer, which is right before the call runs: a yes given as the run ends
// still denies. After Ctrl-C the loop finishes its turn with the ended
// context, and a mutating tool may not stop by itself on it.
//
// The call is described in every mode, so the report says what it did. A
// description that fails, panics or is empty denies the call: nobody can
// approve what they can't see. Invalid parameters reach the model as such, so
// it can correct the call. A lost connection keeps its kind, which ends the
// run, with NothingRan set, so the report records the call as denied.
func (l *Loop) approve(ctx context.Context, final bool, tool Tool, params json.RawMessage) (string, error) {
	if err := ended(ctx); err != nil {
		return "", err
	}
	if final {
		return "", denied("the run is ending", nil)
	}
	description, err := l.describe(ctx, tool, params)
	switch {
	case domain.KindOf(err) == domain.KindInvalidParams:
		return "", err
	case domain.KindOf(err) == domain.KindConnectionLost:
		return "", &domain.ToolError{Kind: domain.KindConnectionLost, Message: deniedPrefix + "describing it failed", Err: err, NothingRan: true}
	case err != nil:
		return "", denied("describing it failed", err)
	}
	if l.cfg.Approval == domain.ApprovalConfirm {
		if err := l.confirm(ctx, Action{Tool: tool.Name(), Description: description, Params: params}); err != nil {
			return description, err
		}
	}
	return description, ended(ctx)
}

// describe returns what a call would do: the text of the tool's Describe
// method, or the tool's own description when it has no such method. A
// Describe that panics fails as a tool that panics does in Execute, and its
// value is never shown.
func (l *Loop) describe(ctx context.Context, tool Tool, params json.RawMessage) (text string, err error) {
	d, ok := tool.(describer)
	if !ok {
		return tool.Description(), nil
	}
	defer func() {
		if v := recover(); v != nil {
			l.log.Debug("tool description panicked", "tool", tool.Name(), "panic_type", fmt.Sprintf("%T", v), "stack", string(debug.Stack()))
			text, err = "", &domain.ToolError{
				Kind:    domain.KindFailed,
				Message: fmt.Sprintf("internal error in tool %q, please report it as a bug", tool.Name()),
			}
		}
	}()
	text, err = d.Describe(ctx, params)
	if err == nil && strings.TrimSpace(text) == "" {
		err = errors.New("the tool said nothing about what it would do")
	}
	return text, err
}

// confirm asks the user to approve a mutating call. It returns a denied
// error, saying why, unless the user said yes while the run was live.
func (l *Loop) confirm(ctx context.Context, a Action) error {
	if l.cfg.Confirmer == nil {
		return denied("no confirmer is configured to approve it", nil)
	}
	// Describing the call can take the last of the run's time.
	if err := ended(ctx); err != nil {
		return err
	}
	ok, err := l.cfg.Confirmer.Confirm(ctx, a)
	switch {
	case ctx.Err() != nil:
		// Whatever the answer: it came too late.
		return ended(ctx)
	case err != nil:
		// The confirmer says why the user could not be asked.
		return &domain.ToolError{Kind: domain.KindDenied, Message: strings.TrimSuffix(deniedPrefix, ": "), Err: err}
	case !ok:
		return denied("the user declined it", nil)
	default:
		return nil
	}
}

// ended returns the denial of a mutating call once ctx has ended, or nil while
// it is live.
func ended(ctx context.Context) error {
	switch err := ctx.Err(); {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return denied("time ran out", nil)
	default:
		return denied("the run was interrupted", nil)
	}
}

// deniedPrefix starts the message of every call the approval denied, so the
// model reads that nothing ran.
const deniedPrefix = "this action was not run: "

func denied(why string, err error) error {
	return &domain.ToolError{Kind: domain.KindDenied, Message: deniedPrefix + why, Err: err}
}
