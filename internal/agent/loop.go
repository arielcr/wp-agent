package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sort"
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

// New validates cfg and returns a Loop.
func New(cfg Config) (*Loop, error) {
	if cfg.Model == nil {
		return nil, errors.New("agent: model is required")
	}
	l := &Loop{cfg: cfg, log: cfg.Logger, tools: make(map[string]Tool, len(cfg.Tools))}
	if l.log == nil {
		l.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	for _, t := range cfg.Tools {
		if _, dup := l.tools[t.Name()]; dup {
			return nil, fmt.Errorf("agent: duplicate tool %q", t.Name())
		}
		l.tools[t.Name()] = t
		l.specs = append(l.specs, ToolSpec{Name: t.Name(), Description: t.Description(), Schema: t.Schema()})
	}
	// A stable order keeps the prompt cache prefix identical between runs.
	sort.Slice(l.specs, func(i, j int) bool { return l.specs[i].Name < l.specs[j].Name })
	return l, nil
}

// run is the state of one Run call.
type run struct {
	system  string
	history []Message
	out     Outcome
}

// request builds a Request with its own copy of the history, so a model that
// keeps it never sees it change.
func (r *run) request(specs []ToolSpec) Request {
	return Request{System: r.system, Tools: slices.Clone(specs), Messages: slices.Clone(r.history)}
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
// is done or the model ends its turn. It never fails because of a tool or
// model error: those end up in the Outcome.
func (l *Loop) Run(ctx context.Context, system, first string) Outcome {
	r := &run{system: system, history: []Message{{Role: RoleUser, Text: first}}}
	for {
		resp, err := l.cfg.Model.Next(ctx, r.request(l.specs))
		if err != nil {
			r.out.Reason = "model error: " + err.Error()
			return r.out
		}
		r.record(resp)
		l.log.Debug("model turn", "iteration", r.out.Iterations, "model", resp.Model,
			"input_tokens", resp.Usage.Input, "output_tokens", resp.Usage.Output)
		r.history = append(r.history, resp.Message)

		calls := resp.Message.Calls
		if len(calls) == 0 {
			r.out.Text = resp.Message.Text
			return r.out
		}
		results, done := l.runCalls(ctx, r.out.Iterations, calls)
		r.history = append(r.history, Message{Role: RoleUser, Results: results})
		if done {
			r.out.Done = true
			return r.out
		}
	}
}

// runCalls executes calls one at a time, in order. It reports whether any of
// them returned a done result.
func (l *Loop) runCalls(ctx context.Context, iteration int, calls []ToolCall) ([]ToolResult, bool) {
	results := make([]ToolResult, 0, len(calls))
	done := false
	for _, call := range calls {
		res, isDone := l.runCall(ctx, iteration, call)
		results = append(results, res)
		done = done || isDone
	}
	return results, done
}

// runCall executes one call and reports it to the logger and OnTool.
func (l *Loop) runCall(ctx context.Context, iteration int, call ToolCall) (ToolResult, bool) {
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
	l.log.Debug("tool call", "iteration", iteration, "tool", call.Name, "params", string(params),
		"duration", elapsed, "result_bytes", len(out.Content), "error", err)
	if l.cfg.OnTool != nil {
		l.cfg.OnTool(ToolEvent{
			Iteration: iteration, Name: call.Name, Params: params,
			Summary: res.Summary, Err: err, Duration: elapsed,
		})
	}
	return out, err == nil && res.Done
}

// execute finds and runs the named tool.
func (l *Loop) execute(ctx context.Context, name string, params json.RawMessage) (Result, error) {
	tool, ok := l.tools[name]
	if !ok {
		return Result{}, &domain.ToolError{Kind: domain.KindUnknownTool, Message: fmt.Sprintf("unknown tool %q", name)}
	}
	return tool.Execute(ctx, params)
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
