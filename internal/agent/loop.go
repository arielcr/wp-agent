package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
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
	turn := l.runCalls(toolCtx, r.out.Iterations, calls)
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
func (l *Loop) runCalls(toolCtx context.Context, iteration int, calls []ToolCall) turnResult {
	turn := turnResult{results: make([]ToolResult, 0, len(calls))}
	for _, call := range calls {
		c := l.runCall(toolCtx, iteration, call)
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
func (l *Loop) runCall(ctx context.Context, iteration int, call ToolCall) callOutcome {
	params := call.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	start := time.Now()
	res, err := l.execute(ctx, call.Name, params)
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
	if err != nil {
		attrs = append(attrs, "error", err)
	}
	l.log.Debug("tool call", attrs...)
	if l.cfg.OnTool != nil {
		l.cfg.OnTool(ToolEvent{
			Iteration: iteration, Name: call.Name, Params: params,
			Summary: res.Summary, Warn: res.Warn, NotRun: res.NotRun, Err: err, Duration: elapsed,
		})
	}
	return callOutcome{
		result:   out,
		done:     err == nil && res.Done,
		connLost: domain.KindOf(err) == domain.KindConnectionLost,
	}
}

// execute finds and runs the named tool.
func (l *Loop) execute(ctx context.Context, name string, params json.RawMessage) (Result, error) {
	tool, ok := l.tools[name]
	if !ok {
		return Result{}, &domain.ToolError{Kind: domain.KindUnknownTool, Message: fmt.Sprintf("unknown tool %q", name)}
	}
	if tool.Permission() == domain.PermissionMutating && l.cfg.Approval == domain.ApprovalConfirm {
		if err := l.confirm(ctx, tool, params); err != nil {
			return Result{}, err
		}
	}
	return Execute(ctx, l.log, tool, params)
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

// confirm asks the user to approve a mutating call. It returns a denied
// error, saying why, unless the user said yes.
func (l *Loop) confirm(ctx context.Context, tool Tool, params json.RawMessage) error {
	if l.cfg.Confirmer == nil {
		return denied("no confirmer is configured to approve it", nil)
	}
	ok, err := l.cfg.Confirmer.Confirm(ctx, Action{Tool: tool.Name(), Description: tool.Description(), Params: params})
	switch {
	case err != nil:
		return denied("the confirmation failed", err)
	case !ok:
		return denied("the user declined it", nil)
	case ctx.Err() != nil:
		return denied("time ran out or the run was cancelled while it waited for approval", ctx.Err())
	default:
		return nil
	}
}

func denied(why string, err error) error {
	return &domain.ToolError{Kind: domain.KindDenied, Message: "this action was not run: " + why, Err: err}
}
