package anthropic

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

// turn is an assistant turn as it goes back to the API, kept in
// agent.Message.Provider. The loop passes it back untouched, so every later
// request repeats the same blocks in the same order, thinking blocks and their
// signatures included. Claude ties thinking to the exact conversation, and an
// unchanged prefix keeps the prompt cache valid.
type turn struct {
	content []sdk.BetaContentBlockParamUnion
}

// params builds the request for req. The result depends only on req, so the
// same history always gives the same bytes.
func (m *Model) params(req agent.Request) (sdk.BetaMessageNewParams, error) {
	tools, err := toolParams(req.Tools)
	if err != nil {
		return sdk.BetaMessageNewParams{}, err
	}
	msgs, err := messageParams(req.Messages)
	if err != nil {
		return sdk.BetaMessageNewParams{}, err
	}
	p := sdk.BetaMessageNewParams{
		Model:     m.model,
		MaxTokens: outputCap(req.MaxOutputTokens),
		Tools:     tools,
		Messages:  msgs,
		// Automatic caching: the breakpoint goes on the last block and moves
		// forward each turn, so the conversation so far is read from the cache.
		CacheControl: sdk.NewBetaCacheControlEphemeralParam(),
		OutputConfig: sdk.BetaOutputConfigParam{Effort: sdk.BetaOutputConfigEffort(m.effort)},
		// A refused turn is answered by the model Anthropic recommends for the
		// refusal's category, inside the same call.
		Fallbacks: sdk.BetaFallbacksParamOfDefault(),
		Betas:     []sdk.AnthropicBeta{sdk.AnthropicBetaServerSideFallback2026_07_01},
		// Thinking is left out: omitted means adaptive, and "disabled" is a 400
		// on current models. ToolChoice is left out too: forcing a tool is a
		// 400 on current models.
	}
	if req.System != "" {
		// A breakpoint after the system prompt caches the tools and the system
		// prompt, which every request of a run shares.
		p.System = []sdk.BetaTextBlockParam{{Text: req.System, CacheControl: sdk.NewBetaCacheControlEphemeralParam()}}
	}
	return p, nil
}

// outputCap is the max_tokens of a request: the loop's cap when it is lower
// than the adapter's own, which applies otherwise.
func outputCap(loopCap int64) int64 {
	if loopCap > 0 && loopCap < maxTokens {
		return loopCap
	}
	return maxTokens
}

// toolParams describes the tools. Every tool is strict, so the API holds the
// model's input to the schema.
//
// eager_input_streaming is left off. It would only make a large input arrive
// sooner, and ours are a few dozen bytes. With it, the API stops buffering and
// validating each value, so a call can arrive as invalid or partial JSON, and
// the SDK's accumulator then replaces such an input with {}: the tool would
// run with its defaults instead of failing.
func toolParams(specs []agent.ToolSpec) ([]sdk.BetaToolUnionParam, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if len(specs) > maxStrictTools {
		return nil, fmt.Errorf("anthropic: %d strict tools: strict tool use allows at most %d in a request", len(specs), maxStrictTools)
	}
	var counts schemaCounts
	tools := make([]sdk.BetaToolUnionParam, 0, len(specs))
	for _, spec := range specs {
		schema, err := inputSchema(spec.Schema, &counts)
		if err != nil {
			return nil, fmt.Errorf("anthropic: tool %q: %w", spec.Name, err)
		}
		tool := sdk.BetaToolParam{Name: spec.Name, InputSchema: schema, Strict: sdk.Bool(true)}
		if spec.Description != "" {
			tool.Description = sdk.String(spec.Description)
		}
		tools = append(tools, sdk.BetaToolUnionParam{OfTool: &tool})
	}
	if err := counts.check(); err != nil {
		return nil, err
	}
	return tools, nil
}

// messageParams converts the history. An assistant message without content is
// left out, because the API doesn't accept it back.
func messageParams(history []agent.Message) ([]sdk.BetaMessageParam, error) {
	out := make([]sdk.BetaMessageParam, 0, len(history))
	for i, msg := range history {
		switch msg.Role {
		case agent.RoleUser:
			blocks, err := userContent(msg)
			if err != nil {
				return nil, fmt.Errorf("anthropic: message %d: %w", i, err)
			}
			out = append(out, sdk.NewBetaUserMessage(blocks...))
		case agent.RoleAssistant:
			blocks, err := assistantContent(msg)
			if err != nil {
				return nil, fmt.Errorf("anthropic: message %d: %w", i, err)
			}
			if len(blocks) == 0 {
				continue
			}
			out = append(out, sdk.BetaMessageParam{OfAssistant: &sdk.BetaAssistantMessageParam{Content: blocks}})
		default:
			return nil, fmt.Errorf("anthropic: message %d has an unknown role %q", i, msg.Role)
		}
	}
	return out, nil
}

// userContent converts a user message: its text, or all its tool results in
// one message with nothing next to them. Text after tool results teaches the
// model to end its turn after every tool call.
func userContent(msg agent.Message) ([]sdk.BetaContentBlockParamUnion, error) {
	switch {
	case len(msg.Results) > 0 && msg.Text != "":
		return nil, errors.New("a user message holds text or tool results, not both")
	case len(msg.Results) > 0:
		blocks := make([]sdk.BetaContentBlockParamUnion, 0, len(msg.Results))
		for _, r := range msg.Results {
			blocks = append(blocks, toolResult(r))
		}
		return blocks, nil
	case msg.Text != "":
		return []sdk.BetaContentBlockParamUnion{sdk.NewBetaTextBlock(msg.Text)}, nil
	default:
		return nil, errors.New("the user message is empty")
	}
}

// toolResult converts one result. An empty result has no content at all,
// because an empty text block is a 400.
func toolResult(r agent.ToolResult) sdk.BetaContentBlockParamUnion {
	block := sdk.BetaToolResultBlockParam{ToolUseID: r.CallID}
	if r.Content != "" {
		block.Content = []sdk.BetaToolResultBlockParamContentUnion{{OfText: &sdk.BetaTextBlockParam{Text: r.Content}}}
	}
	if r.IsError {
		block.IsError = sdk.Bool(true)
	}
	return sdk.BetaContentBlockParamUnion{OfToolResult: &block}
}

// assistantContent returns the blocks of an assistant message: the turn that
// this adapter kept, or for a message it didn't produce, such as one a test
// builds, its text and tool calls.
func assistantContent(msg agent.Message) ([]sdk.BetaContentBlockParamUnion, error) {
	switch p := msg.Provider.(type) {
	case turn:
		return p.content, nil
	case nil:
		var blocks []sdk.BetaContentBlockParamUnion
		if msg.Text != "" {
			blocks = append(blocks, sdk.NewBetaTextBlock(msg.Text))
		}
		for _, call := range msg.Calls {
			input := call.Params
			if len(input) == 0 {
				input = json.RawMessage(`{}`)
			}
			blocks = append(blocks, sdk.BetaContentBlockParamUnion{
				OfToolUse: &sdk.BetaToolUseBlockParam{ID: call.ID, Name: call.Name, Input: input},
			})
		}
		return blocks, nil
	default:
		return nil, fmt.Errorf("the assistant message holds another provider's data (%T)", p)
	}
}

// response converts a complete answer. Tool calls are returned only when the
// model stopped to call tools: after any other stop the last call can be cut
// off, or, after schema_enforcement_failed, not match its schema.
func response(msg sdk.BetaMessage) agent.Response {
	stop := stopReason(msg.StopReason)
	blocks := sendBack(msg.Content)
	content := make([]sdk.BetaContentBlockParamUnion, 0, len(blocks))
	out := agent.Message{Role: agent.RoleAssistant}
	var text strings.Builder
	for _, block := range blocks {
		content = append(content, block.ToParam())
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "tool_use":
			if stop == agent.StopToolUse {
				out.Calls = append(out.Calls, agent.ToolCall{ID: block.ID, Name: block.Name, Params: bytes.Clone(block.Input)})
			}
		}
	}
	out.Text = text.String()
	out.Provider = turn{content: content}
	resp := agent.Response{Message: out, Stop: stop, Usage: usage(msg.Usage), Model: msg.Model}
	if stop == agent.StopInvalid {
		// It comes from the API, or from a proxy in front of it.
		resp.StopDetail = sanitize.Cut(format.OneLine(sanitize.Text(string(msg.StopReason))), maxStopDetailChars)
	}
	// Accumulate names the model of the last fallback block, the one that
	// answered.
	return resp
}

// maxStopDetailChars caps the stop reason that the reason of an unusable answer
// quotes. The API's own are a few words long.
const maxStopDetailChars = 64

// stopReason maps the API's stop reason.
func stopReason(r sdk.BetaStopReason) agent.StopReason {
	switch r {
	case sdk.BetaStopReasonEndTurn:
		return agent.StopEndTurn
	case sdk.BetaStopReasonToolUse:
		return agent.StopToolUse
	case sdk.BetaStopReasonMaxTokens, sdk.BetaStopReasonModelContextWindowExceeded:
		// Both cut the answer short.
		return agent.StopMaxTokens
	case sdk.BetaStopReasonRefusal:
		return agent.StopRefusal
	default:
		// Such as schema_enforcement_failed on a model later than Claude 5.5,
		// whose calls must not run, or pause_turn and stop_sequence, which come
		// from features this adapter doesn't use. The answer is billed, so it
		// comes back with its usage and ends the run.
		return agent.StopInvalid
	}
}

// sendBack applies the "Send the turn back" rules of server-side fallback
// (https://platform.claude.com/docs/en/build-with-claude/refusals-and-fallback/server-side-fallback/responses).
// They matter only after a refusal partway through a stream, when blocks come
// before the last fallback block: those were written by a model that
// declined. Its text stays, because the fallback model continued from it. Its
// tool calls, thinking and connector text go, and a server tool call stays
// only with its result. Fallback blocks stay where they are, and so does
// everything after the last one.
func sendBack(content []sdk.BetaContentBlockUnion) []sdk.BetaContentBlockUnion {
	last := -1
	for i, block := range content {
		if block.Type == "fallback" {
			last = i
		}
	}
	kept := make([]sdk.BetaContentBlockUnion, 0, len(content))
	for i, block := range content {
		if i < last {
			switch block.Type {
			case "tool_use", "thinking", "redacted_thinking", "connector_text":
				continue
			case "server_tool_use":
				if !slices.ContainsFunc(content, func(b sdk.BetaContentBlockUnion) bool { return b.ToolUseID == block.ID }) {
					continue
				}
			}
		}
		kept = append(kept, block)
	}
	return kept
}

// usage maps the token counts. After a fallback the top-level counts cover
// only the attempt that answered, and usage.iterations has an entry for each
// attempt. A declined attempt is billed when it wrote output, and in some
// refusal categories when it didn't, so every attempt counts against the
// budget.
func usage(u sdk.BetaUsage) domain.Usage {
	fellBack := slices.ContainsFunc(u.Iterations, func(it sdk.BetaIterationsUsageItemUnion) bool {
		return it.Type == "fallback_message"
	})
	if !fellBack {
		return domain.Usage{
			Input: u.InputTokens, Output: u.OutputTokens,
			CacheRead: u.CacheReadInputTokens, CacheWrite: u.CacheCreationInputTokens,
		}
	}
	var sum domain.Usage
	for _, it := range u.Iterations {
		if it.Type != "message" && it.Type != "fallback_message" {
			continue
		}
		sum.Input += it.InputTokens
		sum.Output += it.OutputTokens
		sum.CacheRead += it.CacheReadInputTokens
		sum.CacheWrite += it.CacheCreationInputTokens
	}
	return sum
}
