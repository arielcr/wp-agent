package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/testenv"
)

// No test here may reach the real API, which bills its owner. Every client
// points at a local httptest server with a fake key, its transport refuses any
// host that isn't a loopback address, and isolate hides the machine's own
// credentials from the SDK.

// isolate hides the machine's credentials from the SDK. An explicit key
// already turns its default chain off; this makes sure.
func isolate(t *testing.T) {
	t.Helper()
	testenv.IsolateAnthropic(t)
}

// loopbackOnly fails every request whose host isn't a loopback IP address,
// before anything is dialed, so a mistake in a test can't reach the network.
type loopbackOnly struct{ next http.RoundTripper }

func (l loopbackOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if ip := net.ParseIP(r.URL.Hostname()); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("test transport: refused a request to %q: tests may only reach loopback addresses", r.URL.Host)
	}
	return l.next.RoundTrip(r)
}

// reply is one canned answer of the fake API.
type reply struct {
	status int
	header map[string]string
	body   string
	// hang makes the handler wait until the client gives up.
	hang bool
}

// stream reads a hand-written event stream from testdata.
func stream(t *testing.T, name string) reply {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // A fixed name in testdata.
	require.NoError(t, err)
	return events(string(data))
}

// events answers with an event stream given inline.
func events(body string) reply {
	return reply{status: http.StatusOK, header: map[string]string{"Content-Type": "text/event-stream"}, body: body}
}

// apiError answers with an error in the documented shape, with the request ID
// in the header as the API sends it. retry-after-ms of 0 keeps the SDK's
// retries from waiting.
func apiError(status int, errType, message string) reply {
	body, _ := json.Marshal(map[string]any{
		"type":       "error",
		"error":      map[string]any{"type": errType, "message": message},
		"request_id": "req_test",
	})
	return reply{
		status: status,
		header: map[string]string{"Content-Type": "application/json", "retry-after-ms": "0", "request-id": "req_test"},
		body:   string(body),
	}
}

// received is one request the fake API got.
type received struct {
	path   string
	header http.Header
	body   []byte
}

// fakeAPI is a local stand-in for the Messages API. It answers requests with
// its replies in order and records them.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	replies  []reply
	requests []received
}

func newFakeAPI(t *testing.T, replies ...reply) *fakeAPI {
	t.Helper()
	isolate(t)
	f := &fakeAPI{t: t, replies: replies}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read request body: %v", err)
	}
	f.mu.Lock()
	f.requests = append(f.requests, received{path: r.URL.Path, header: r.Header.Clone(), body: body})
	n := len(f.requests)
	f.mu.Unlock()
	if n > len(f.replies) {
		f.t.Errorf("unexpected request %d", n)
		http.Error(w, "unexpected request", http.StatusTeapot)
		return
	}
	rep := f.replies[n-1]
	if rep.hang {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
			f.t.Error("the client never gave up")
		}
		return
	}
	for k, v := range rep.header {
		w.Header().Set(k, v)
	}
	w.WriteHeader(rep.status)
	_, _ = io.WriteString(w, rep.body)
}

// options point a client at the fake API with a fake key and the loopback
// guard. They come after the adapter's own options, as the CLI's will.
func (f *fakeAPI) options() []option.RequestOption {
	return []option.RequestOption{
		option.WithBaseURL(f.srv.URL),
		option.WithAPIKey("test-key"),
		option.WithHTTPClient(&http.Client{Transport: loopbackOnly{next: f.srv.Client().Transport}}),
	}
}

func (f *fakeAPI) model(cfg Config) *Model {
	cfg.Options = append(cfg.Options, f.options()...)
	return New(cfg)
}

func (f *fakeAPI) request(i int) received {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Greater(f.t, len(f.requests), i, "request %d was not sent", i)
	return f.requests[i]
}

func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// messages decodes the messages of a request body, one raw JSON value each.
func messages(t *testing.T, body []byte) []json.RawMessage {
	t.Helper()
	var req struct {
		Messages []json.RawMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(body, &req))
	return req.Messages
}

func userText(text string) agent.Message { return agent.Message{Role: agent.RoleUser, Text: text} }

const findInCodeSchema = `{
  "type": "object",
  "properties": {
    "text": {"type": "string", "description": "The text to search for."},
    "limit": {"type": "integer", "description": "How many matches to list, from 1 to 50."}
  },
  "required": ["text"],
  "additionalProperties": false
}`

func TestRequestBody(t *testing.T) {
	api := newFakeAPI(t, stream(t, "text.sse"))
	_, err := api.model(Config{}).Next(context.Background(), agent.Request{
		System: "You investigate WordPress findings.",
		Tools: []agent.ToolSpec{
			{Name: "find_in_code", Description: "Search the installed code.", Schema: json.RawMessage(findInCodeSchema)},
			{Name: "list_plugins", Description: "List the plugins.", Schema: json.RawMessage(`{"type":"object","properties":{}}`)},
		},
		Messages: []agent.Message{userText("Investigate the findings.")},
	})
	require.NoError(t, err)

	req := api.request(0)
	var pretty bytes.Buffer
	require.NoError(t, json.Indent(&pretty, req.body, "", "  "))
	t.Logf("request body:\n%s", pretty.String())

	assert.Equal(t, "/v1/messages", req.path)
	assert.Equal(t, "server-side-fallback-2026-07-01", req.header.Get("anthropic-beta"))
	assert.Equal(t, "Bearer test-key", req.header.Get("Authorization"), "the fake key, never one from the machine")
	assert.JSONEq(t, `{
	  "model": "claude-sonnet-5-5",
	  "max_tokens": 32000,
	  "stream": true,
	  "cache_control": {"type": "ephemeral"},
	  "output_config": {"effort": "high"},
	  "fallbacks": "default",
	  "system": [{"type": "text", "text": "You investigate WordPress findings.", "cache_control": {"type": "ephemeral"}}],
	  "tools": [
	    {
	      "name": "find_in_code",
	      "description": "Search the installed code.",
	      "strict": true,
	      "input_schema": {
	        "type": "object",
	        "properties": {
	          "text": {"type": "string", "description": "The text to search for."},
	          "limit": {"type": "integer", "description": "How many matches to list, from 1 to 50."}
	        },
	        "required": ["text"],
	        "additionalProperties": false
	      }
	    },
	    {
	      "name": "list_plugins",
	      "description": "List the plugins.",
	      "strict": true,
	      "input_schema": {"type": "object", "properties": {}, "additionalProperties": false}
	    }
	  ],
	  "messages": [{"role": "user", "content": [{"type": "text", "text": "Investigate the findings."}]}]
	}`, string(req.body))

	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(req.body, &fields))
	assert.NotContains(t, fields, "thinking", "omitted thinking means adaptive; disabled is a 400")
	assert.NotContains(t, fields, "tool_choice", "forced tool choice is a 400 on current models")
}

// TestRequestMaxTokens checks that the loop's output cap, what is left of the
// token budget, reaches max_tokens, and never raises the adapter's own cap.
func TestRequestMaxTokens(t *testing.T) {
	tests := []struct {
		name string
		cap  int64
		want int64
	}{
		{"no cap from the loop", 0, 32000},
		{"less left than the default", 5_000, 5_000},
		{"the floor", domain.MinTokenBudget, domain.MinTokenBudget},
		{"exactly the default", 32_000, 32000},
		{"more left than the default", 90_000, 32000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t, stream(t, "text.sse"))
			_, err := api.model(Config{}).Next(context.Background(), agent.Request{
				Messages: []agent.Message{userText("Hi")}, MaxOutputTokens: tt.cap,
			})
			require.NoError(t, err)

			var body struct {
				MaxTokens int64 `json:"max_tokens"`
			}
			require.NoError(t, json.Unmarshal(api.request(0).body, &body))
			assert.Equal(t, tt.want, body.MaxTokens)
		})
	}
}

func TestRequestModelAndEffort(t *testing.T) {
	api := newFakeAPI(t, stream(t, "text.sse"))
	_, err := api.model(Config{Model: "claude-opus-5-5", Effort: "high"}).
		Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.NoError(t, err)

	var body struct {
		Model        string          `json:"model"`
		OutputConfig json.RawMessage `json:"output_config"`
		System       json.RawMessage `json:"system"`
		Tools        json.RawMessage `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(api.request(0).body, &body))
	assert.Equal(t, "claude-opus-5-5", body.Model)
	assert.JSONEq(t, `{"effort":"high"}`, string(body.OutputConfig))
	assert.Nil(t, body.System, "an empty system prompt is left out")
	assert.Nil(t, body.Tools, "no tools are left out")
}

func TestToolSchemaRejected(t *testing.T) {
	object := func(props string) string {
		return `{"type":"object","properties":{` + props + `},"additionalProperties":false}`
	}
	tests := []struct {
		name, schema, want string
	}{
		{"minimum", object(`"limit":{"type":"integer","minimum":1}`), `doesn't support "minimum"`},
		{"maximum", object(`"limit":{"type":"integer","maximum":50}`), `doesn't support "maximum"`},
		{"exclusiveMinimum", object(`"limit":{"type":"number","exclusiveMinimum":0}`), `doesn't support "exclusiveMinimum"`},
		{"multipleOf", object(`"limit":{"type":"integer","multipleOf":5}`), `doesn't support "multipleOf"`},
		{"minLength", object(`"text":{"type":"string","minLength":3}`), `accepts "minLength" but doesn't enforce it`},
		{"maxLength", object(`"text":{"type":"string","maxLength":200}`), `accepts "maxLength" but doesn't enforce it`},
		{"nested in items", object(`"names":{"type":"array","items":{"type":"string","maxLength":5}}`), "properties.names.items"},
		{"maxItems", object(`"names":{"type":"array","items":{"type":"string"},"maxItems":3}`), `doesn't support "maxItems"`},
		{"uniqueItems", object(`"names":{"type":"array","items":{"type":"string"},"uniqueItems":true}`), `doesn't support "uniqueItems"`},
		{"prefixItems", object(`"pair":{"type":"array","prefixItems":[{"type":"string"}]}`), `doesn't support "prefixItems"`},
		{"contains", object(`"names":{"type":"array","contains":{"type":"string"}}`), `doesn't support "contains"`},
		{"minItems above 1", object(`"names":{"type":"array","items":{"type":"string"},"minItems":2}`), `"minItems"`},
		{"oneOf", object(`"v":{"oneOf":[{"type":"string"},{"type":"integer"}]}`), `doesn't support "oneOf"`},
		{"not", object(`"v":{"not":{"type":"string"}}`), `doesn't support "not"`},
		{"other additionalProperties", `{"type":"object","properties":{},"additionalProperties":true}`, "additionalProperties"},
		{"nested object without additionalProperties", object(`"opts":{"type":"object","properties":{}}`), "properties.opts"},
		{"anyOf next to type", object(`"v":{"type":"string","anyOf":[{"type":"string"},{"type":"null"}]}`), `"anyOf" next to "type"`},
		{"anyOf next to properties", `{"type":"object","properties":{},"additionalProperties":false,"anyOf":[{"type":"object","properties":{},"additionalProperties":false}]}`, `"anyOf" next to`},
		{"allOf with conflicting types", object(`"v":{"allOf":[{"type":"string"},{"type":"integer"}]}`), `"allOf" with conflicting types`},
		{"allOf of two with a $ref", `{"type":"object","properties":{"v":{"allOf":[{"$ref":"#/$defs/s"},{"type":"string"}]}},"additionalProperties":false,"$defs":{"s":{"type":"string"}}}`, `"allOf"`},
		{"allOf of two with an anyOf", object(`"v":{"allOf":[{"anyOf":[{"type":"string"}]},{"type":"string"}]}`), `"allOf"`},
		{"complex enum", object(`"v":{"enum":["a",{"b":1}]}`), `"enum"`},
		{"complex const", object(`"v":{"const":[1,2]}`), `"const"`},
		{"external $ref", object(`"v":{"$ref":"https://example.com/schema.json"}`), "external"},
		{"recursive $defs", `{"type":"object","properties":{"tree":{"$ref":"#/$defs/node"}},"additionalProperties":false,` +
			`"$defs":{"node":{"type":"object","properties":{"children":{"type":"array","items":{"$ref":"#/$defs/node"}}},"additionalProperties":false}}}`, "recursive"},
		{"recursive through two definitions", `{"type":"object","properties":{"a":{"$ref":"#/definitions/a"}},"additionalProperties":false,` +
			`"definitions":{"a":{"anyOf":[{"$ref":"#/definitions/b"},{"type":"null"}]},"b":{"anyOf":[{"$ref":"#/definitions/a"},{"type":"null"}]}}}`, "recursive"},
		{"reference to the root", object(`"child":{"$ref":"#"}`), "recursive"},
		{"not an object", `{"type":"string"}`, `"object"`},
		{"no schema", ``, "schema"},
		{"broken JSON", `{"type":`, "schema"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t)
			_, err := api.model(Config{}).Next(context.Background(), agent.Request{
				Tools:    []agent.ToolSpec{{Name: "acme_tool", Description: "d", Schema: json.RawMessage(tt.schema)}},
				Messages: []agent.Message{userText("Hi")},
			})
			require.Error(t, err)
			t.Logf("error: %v", err)
			assert.Contains(t, err.Error(), "acme_tool")
			assert.Contains(t, err.Error(), tt.want)
			assert.Zero(t, api.count(), "nothing is sent")
		})
	}
}

func TestToolSchemaAccepted(t *testing.T) {
	object := func(props string) string {
		return `{"type":"object","properties":{` + props + `},"additionalProperties":false}`
	}
	tests := []struct{ name, schema string }{
		{"a property called minimum", object(`"minimum":{"type":"string"}`)},
		{"anyOf next to annotations", object(`"v":{"title":"V","description":"d","anyOf":[{"type":"string"},{"type":"null"}]}`)},
		{"allOf of one $ref", `{"type":"object","properties":{"v":{"allOf":[{"$ref":"#/$defs/s"}]}},"additionalProperties":false,"$defs":{"s":{"type":"string"}}}`},
		{"allOf of agreeing schemas", object(`"v":{"allOf":[{"type":"string"},{"type":"string","format":"date"}]}`)},
		{"a chain of definitions", `{"type":"object","properties":{"a":{"$ref":"#/$defs/a"}},"additionalProperties":false,` +
			`"$defs":{"a":{"type":"array","items":{"$ref":"#/$defs/b"}},"b":{"type":"string","pattern":"^[a-z]+$"}}}`},
		{"minItems of 1", object(`"names":{"type":"array","items":{"type":"string"},"minItems":1}`)},
		{"plain enum and const", object(`"v":{"enum":["a",1,true,null]},"w":{"const":"x"}`)},
		{"top-level additionalProperties left out", `{"type":"object","properties":{"v":{"type":"string"}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t, stream(t, "text.sse"))
			_, err := api.model(Config{}).Next(context.Background(), agent.Request{
				Tools:    []agent.ToolSpec{{Name: "acme_tool", Description: "d", Schema: json.RawMessage(tt.schema)}},
				Messages: []agent.Message{userText("Hi")},
			})
			require.NoError(t, err)
		})
	}
}

func TestToolSchemaKeepsOtherKeywords(t *testing.T) {
	api := newFakeAPI(t, stream(t, "text.sse"))
	_, err := api.model(Config{}).Next(context.Background(), agent.Request{
		Tools: []agent.ToolSpec{{
			Name: "acme_tool", Description: "d",
			Schema: json.RawMessage(`{"type":"object","description":"Parameters.","properties":{"slug":{"$ref":"#/$defs/slug"}},` +
				`"$defs":{"slug":{"type":"string","pattern":"^[a-z-]+$"}}}`),
		}},
		Messages: []agent.Message{userText("Hi")},
	})
	require.NoError(t, err)

	var body struct {
		Tools []struct {
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(api.request(0).body, &body))
	require.Len(t, body.Tools, 1)
	assert.JSONEq(t, `{
	  "type": "object",
	  "description": "Parameters.",
	  "properties": {"slug": {"$ref": "#/$defs/slug"}},
	  "$defs": {"slug": {"type": "string", "pattern": "^[a-z-]+$"}},
	  "additionalProperties": false
	}`, string(body.Tools[0].InputSchema))
}

// paramsSchema is an object schema with optional string parameters and
// required parameters of a union type.
func paramsSchema(optional, unions int) string {
	props := map[string]any{}
	var required []string
	for i := range optional {
		props[fmt.Sprintf("opt%d", i)] = map[string]any{"type": "string"}
	}
	for i := range unions {
		name := fmt.Sprintf("union%d", i)
		props[name] = map[string]any{"type": []string{"string", "null"}}
		required = append(required, name)
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	b, _ := json.Marshal(schema)
	return string(b)
}

// toolSpecs names one tool for each schema.
func toolSpecs(schemas ...string) []agent.ToolSpec {
	specs := make([]agent.ToolSpec, 0, len(schemas))
	for i, s := range schemas {
		specs = append(specs, agent.ToolSpec{Name: fmt.Sprintf("acme_tool_%02d", i), Description: "d", Schema: json.RawMessage(s)})
	}
	return specs
}

func TestStrictSchemaLimits(t *testing.T) {
	repeat := func(n int, schema string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = schema
		}
		return out
	}
	empty := paramsSchema(0, 0)
	nested := `{"type":"object","properties":{` +
		`"opts":{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"}},"additionalProperties":false},` +
		`"either":{"anyOf":[{"type":"string"},{"type":"null"}]}},"required":["opts","either"],"additionalProperties":false}`
	tests := []struct {
		name    string
		schemas []string
		want    string
	}{
		{"20 strict tools", repeat(20, empty), ""},
		{"21 strict tools", repeat(21, empty), "21 strict tools"},
		{"24 optional parameters", []string{paramsSchema(12, 0), paramsSchema(12, 0)}, ""},
		{"25 optional parameters", []string{paramsSchema(12, 0), paramsSchema(13, 0)}, "25 optional parameters"},
		// 23 optional at the top, plus 2 inside a nested object.
		{"nested optional parameters count", []string{paramsSchema(23, 0), nested}, "25 optional parameters"},
		{"16 union parameters", []string{paramsSchema(0, 8), paramsSchema(0, 8)}, ""},
		{"17 union parameters", []string{paramsSchema(0, 8), paramsSchema(0, 9)}, "17 parameters with union types"},
		// 16 type arrays, plus one anyOf.
		{"anyOf counts as a union", []string{paramsSchema(0, 16), nested}, "17 parameters with union types"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var replies []reply
			if tt.want == "" {
				replies = append(replies, stream(t, "text.sse"))
			}
			api := newFakeAPI(t, replies...)
			_, err := api.model(Config{}).Next(context.Background(), agent.Request{
				Tools: toolSpecs(tt.schemas...), Messages: []agent.Message{userText("Hi")},
			})
			if tt.want == "" {
				require.NoError(t, err)
				assert.Equal(t, 1, api.count())
				return
			}
			require.Error(t, err)
			t.Logf("error: %v", err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Zero(t, api.count(), "nothing is sent")
		})
	}
}

func TestResponse(t *testing.T) {
	tests := []struct {
		file string
		want agent.Response
	}{
		{"text.sse", agent.Response{
			Message: agent.Message{Role: agent.RoleAssistant, Text: "Two page-cache plugins are active."},
			Stop:    agent.StopEndTurn,
			Usage:   domain.Usage{Input: 100, Output: 50, CacheRead: 300, CacheWrite: 20},
			Model:   "claude-sonnet-5-5",
		}},
		{"tool_call.sse", agent.Response{
			Message: agent.Message{
				Role: agent.RoleAssistant, Text: "I'll check the login page.",
				Calls: []agent.ToolCall{{ID: "toolu_01HttpCheck", Name: "http_check", Params: json.RawMessage(`{"path": "/wp-login.php"}`)}},
			},
			Stop:  agent.StopToolUse,
			Usage: domain.Usage{Input: 472, Output: 89},
			Model: "claude-sonnet-5-5",
		}},
		{"parallel_tool_calls.sse", agent.Response{
			Message: agent.Message{Role: agent.RoleAssistant, Calls: []agent.ToolCall{
				{ID: "toolu_01ListPlugins", Name: "list_plugins", Params: json.RawMessage(`{}`)},
				{ID: "toolu_01FindInCode", Name: "find_in_code", Params: json.RawMessage(`{"text":"acme_cache_"}`)},
			}},
			Stop:  agent.StopToolUse,
			Usage: domain.Usage{Input: 510, Output: 64},
			Model: "claude-sonnet-5-5",
		}},
		{"thinking_tool_call.sse", agent.Response{
			Message: agent.Message{Role: agent.RoleAssistant, Calls: []agent.ToolCall{
				{ID: "toolu_01ReadLog", Name: "read_error_log", Params: json.RawMessage(`{"contains": "acme", "limit": 5}`)},
			}},
			Stop:  agent.StopToolUse,
			Usage: domain.Usage{Input: 640, Output: 120},
			Model: "claude-sonnet-5-5",
		}},
		{"refusal.sse", agent.Response{
			Message: agent.Message{Role: agent.RoleAssistant, Text: "The log shows"},
			Stop:    agent.StopRefusal,
			Usage:   domain.Usage{Input: 300, Output: 4},
			Model:   "claude-sonnet-5-5",
		}},
		// The tool call was cut off, so it must not run.
		{"max_tokens.sse", agent.Response{
			Message: agent.Message{Role: agent.RoleAssistant, Text: "Searching the code."},
			Stop:    agent.StopMaxTokens,
			Usage:   domain.Usage{Input: 800, Output: 32000},
			Model:   "claude-sonnet-5-5",
		}},
		{"context_window.sse", agent.Response{
			Message: agent.Message{Role: agent.RoleAssistant, Text: "The options table holds"},
			Stop:    agent.StopMaxTokens,
			Usage:   domain.Usage{Input: 990000, Output: 10000},
			Model:   "claude-sonnet-5-5",
		}},
		// Only the fallback model's call runs. The model is the one that
		// answered, and the usage counts both attempts, which are both billed.
		{"fallback_midstream.sse", agent.Response{
			Message: agent.Message{
				Role: agent.RoleAssistant, Text: "I'll read the error log. Filtering it by plugin.",
				Calls: []agent.ToolCall{{ID: "toolu_01Fallback", Name: "read_error_log", Params: json.RawMessage(`{"contains": "acme", "limit": 5}`)}},
			},
			Stop:  agent.StopToolUse,
			Usage: domain.Usage{Input: 2450, Output: 150, CacheWrite: 400},
			Model: "claude-sonnet-5",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			api := newFakeAPI(t, stream(t, tt.file))
			got, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
			require.NoError(t, err)
			assert.NotNil(t, got.Message.Provider)
			got.Message.Provider = nil
			assert.Equal(t, tt.want, got)
		})
	}
}

// The second request sends the first answer back. The assistant message must
// hold the blocks of the stream in the same order, thinking and signatures
// included, and after a fallback partway through it leaves out the declining
// model's thinking and tool calls, as the server-side fallback docs say.
func TestSendBack(t *testing.T) {
	tests := []struct {
		file, want string
	}{
		{"thinking_tool_call.sse", `[
		  {"type": "thinking", "thinking": "The finding names a public log. Read it for the plugin.", "signature": "EqQBCgIYAhIMexampleSignatureForTests0=="},
		  {"type": "tool_use", "id": "toolu_01ReadLog", "name": "read_error_log", "input": {"contains": "acme", "limit": 5}}
		]`},
		{"fallback_midstream.sse", `[
		  {"type": "text", "text": "I'll read the error log."},
		  {"type": "fallback", "from": {"model": "claude-sonnet-5-5"}, "to": {"model": "claude-sonnet-5"}, "trigger": {"type": "refusal", "category": "cyber"}},
		  {"type": "thinking", "thinking": "Filter the log by the plugin.", "signature": "EqQBfallbackModelSignature=="},
		  {"type": "text", "text": " Filtering it by plugin."},
		  {"type": "tool_use", "id": "toolu_01Fallback", "name": "read_error_log", "input": {"contains": "acme", "limit": 5}}
		]`},
		{"tool_call.sse", `[
		  {"type": "text", "text": "I'll check the login page."},
		  {"type": "tool_use", "id": "toolu_01HttpCheck", "name": "http_check", "input": {"path": "/wp-login.php"}}
		]`},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			api := newFakeAPI(t, stream(t, tt.file), stream(t, "text.sse"))
			model := api.model(Config{})
			history := []agent.Message{userText("Investigate.")}
			first, err := model.Next(context.Background(), agent.Request{Messages: history})
			require.NoError(t, err)

			var results []agent.ToolResult
			for _, call := range first.Message.Calls {
				results = append(results, agent.ToolResult{CallID: call.ID, Content: "result of " + call.ID})
			}
			history = append(history, first.Message, agent.Message{Role: agent.RoleUser, Results: results})
			_, err = model.Next(context.Background(), agent.Request{Messages: history})
			require.NoError(t, err)

			sent := messages(t, api.request(1).body)
			require.Len(t, sent, 3)
			assert.JSONEq(t, `{"role":"assistant","content":`+tt.want+`}`, string(sent[1]))
			assert.Equal(t, messages(t, api.request(0).body)[0], sent[0], "earlier turns are sent unchanged")
		})
	}
}

func TestToolResultsInOneMessage(t *testing.T) {
	api := newFakeAPI(t, stream(t, "parallel_tool_calls.sse"), stream(t, "text.sse"))
	model := api.model(Config{})
	history := []agent.Message{userText("Investigate.")}
	first, err := model.Next(context.Background(), agent.Request{Messages: history})
	require.NoError(t, err)

	history = append(history, first.Message, agent.Message{Role: agent.RoleUser, Results: []agent.ToolResult{
		{CallID: "toolu_01ListPlugins", Content: "acme-cache 1.2.0 active"},
		{CallID: "toolu_01FindInCode", Content: `{"error":{"kind":"timeout","message":"the search took too long"}}`, IsError: true},
	}})
	_, err = model.Next(context.Background(), agent.Request{Messages: history})
	require.NoError(t, err)

	sent := messages(t, api.request(1).body)
	require.Len(t, sent, 3)
	assert.JSONEq(t, `{"role": "user", "content": [
	  {"type": "tool_result", "tool_use_id": "toolu_01ListPlugins", "content": [{"type": "text", "text": "acme-cache 1.2.0 active"}]},
	  {"type": "tool_result", "tool_use_id": "toolu_01FindInCode", "is_error": true,
	   "content": [{"type": "text", "text": "{\"error\":{\"kind\":\"timeout\",\"message\":\"the search took too long\"}}"}]}
	]}`, string(sent[2]))
}

func TestEmptyToolResult(t *testing.T) {
	api := newFakeAPI(t, stream(t, "text.sse"))
	_, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{
		userText("Investigate."),
		{Role: agent.RoleAssistant, Calls: []agent.ToolCall{{ID: "toolu_01A", Name: "list_plugins"}}},
		{Role: agent.RoleUser, Results: []agent.ToolResult{{CallID: "toolu_01A"}}},
	}})
	require.NoError(t, err)

	sent := messages(t, api.request(0).body)
	require.Len(t, sent, 3)
	assert.JSONEq(t, `{"role":"assistant","content":[{"type":"tool_use","id":"toolu_01A","name":"list_plugins","input":{}}]}`, string(sent[1]))
	assert.JSONEq(t, `{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01A"}]}`, string(sent[2]),
		"an empty text block is a 400, so an empty result has no content")
}

// emptyTurn is a turn with no content, which the docs say can happen after
// tool results.
const emptyTurn = `: Written by hand from the documented event format. Not recorded from the API.
event: message_start
data: {"type":"message_start","message":{"id":"msg_01Empty","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":90,"output_tokens":1}}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":3}}

event: message_stop
data: {"type":"message_stop"}

`

func TestEmptyAssistantMessageLeftOut(t *testing.T) {
	api := newFakeAPI(t, events(emptyTurn), stream(t, "text.sse"))
	model := api.model(Config{})
	history := []agent.Message{userText("Investigate.")}
	first, err := model.Next(context.Background(), agent.Request{Messages: history})
	require.NoError(t, err)
	assert.Equal(t, agent.StopEndTurn, first.Stop)

	history = append(history, first.Message, userText("Submit your report."), agent.Message{Role: agent.RoleAssistant})
	_, err = model.Next(context.Background(), agent.Request{Messages: history})
	require.NoError(t, err)

	sent := messages(t, api.request(1).body)
	require.Len(t, sent, 2)
	assert.JSONEq(t, `{"role":"user","content":[{"type":"text","text":"Investigate."}]}`, string(sent[0]))
	assert.JSONEq(t, `{"role":"user","content":[{"type":"text","text":"Submit your report."}]}`, string(sent[1]))
}

func TestInvalidHistory(t *testing.T) {
	tests := []struct {
		name string
		msg  agent.Message
		want string
	}{
		{"text next to tool results", agent.Message{Role: agent.RoleUser, Text: "and", Results: []agent.ToolResult{{CallID: "a", Content: "b"}}}, "text"},
		{"empty user message", agent.Message{Role: agent.RoleUser}, "empty"},
		{"unknown role", agent.Message{Role: "tool", Text: "x"}, `"tool"`},
		{"foreign provider data", agent.Message{Role: agent.RoleAssistant, Text: "x", Provider: 42}, "int"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t)
			_, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi"), tt.msg}})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "message 1")
			assert.Contains(t, err.Error(), tt.want)
			assert.Zero(t, api.count())
		})
	}
}

func TestStreamErrorEvent(t *testing.T) {
	api := newFakeAPI(t, stream(t, "error.sse"))
	_, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.Error(t, err)
	t.Logf("error: %v", err)
	assert.Contains(t, err.Error(), "overloaded")
	assert.Equal(t, 1, api.count(), "the SDK doesn't retry an error inside a stream")
}

// cutToolTurn starts a turn with one tool call, for streams that end badly.
const cutToolTurn = `event: message_start
data: {"type":"message_start","message":{"id":"msg_01Cut","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":90,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_01Cut","name":"list_plugins","input":{}}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

`

func TestStreamWithoutMessageStop(t *testing.T) {
	api := newFakeAPI(t, events(cutToolTurn+`event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":9}}

`))
	_, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.Error(t, err, "its tool calls must not run")
	assert.Contains(t, err.Error(), "ended early")
}

// An answer that stopped for a reason the loop can't act on is billed, so
// it comes back with its usage, and none of its calls.
func TestUnhandledStopReason(t *testing.T) {
	for _, reason := range []string{"schema_enforcement_failed", "pause_turn", "stop_sequence"} {
		t.Run(reason, func(t *testing.T) {
			api := newFakeAPI(t, events(cutToolTurn+`event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"`+reason+`","stop_sequence":null},"usage":{"output_tokens":9}}

event: message_stop
data: {"type":"message_stop"}

`))
			got, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
			require.NoError(t, err)
			assert.Equal(t, agent.StopInvalid, got.Stop)
			assert.Equal(t, reason, got.StopDetail, "the run's reason names it")
			assert.Empty(t, got.Message.Calls, "its calls must not run")
			assert.Equal(t, domain.Usage{Input: 90, Output: 9}, got.Usage)
			assert.Equal(t, "claude-sonnet-5-5", got.Model)
		})
	}
}

// TestUnhandledStopReasonIsSanitized checks the stop reason that the run's
// reason quotes: it comes from the API, or from a proxy in front of it.
func TestUnhandledStopReasonIsSanitized(t *testing.T) {
	raw := `odd\u001b[31m\njane@example.com ` + strings.Repeat("x", 200)
	api := newFakeAPI(t, events(cutToolTurn+`event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"`+raw+`","stop_sequence":null},"usage":{"output_tokens":9}}

event: message_stop
data: {"type":"message_stop"}

`))
	got, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.NoError(t, err)

	assert.Equal(t, agent.StopInvalid, got.Stop)
	assert.True(t, strings.HasPrefix(got.StopDetail, "odd [email] xxx"), got.StopDetail)
	assert.LessOrEqual(t, len([]rune(got.StopDetail)), 64)
}

func TestAPIErrors(t *testing.T) {
	spendCap := apiError(http.StatusTooManyRequests, "rate_limit_error", "You have reached your API usage limits.")
	spendCap.body = `{"type":"error","error":{"type":"rate_limit_error","message":"You have reached your API usage limits.","details":{"error_code":"enforced_spend_limit_reached"}},"request_id":"req_test"}`
	rateLimit := apiError(http.StatusTooManyRequests, "rate_limit_error", "Number of request tokens has exceeded your per-minute rate limit.")
	overloaded := apiError(529, "overloaded_error", "Overloaded")

	tests := []struct {
		name     string
		replies  []reply
		want     []string
		requests int
	}{
		{
			"unauthorized",
			[]reply{apiError(http.StatusUnauthorized, "authentication_error", "invalid x-api-key")},
			[]string{"ANTHROPIC_API_KEY", "ant auth login"},
			1,
		},
		{"rate limited", []reply{rateLimit, rateLimit, rateLimit}, []string{"rate limit", "req_test"}, 3},
		{"spend cap", []reply{spendCap, spendCap, spendCap}, []string{"usage limit"}, 3},
		{
			"billing",
			[]reply{apiError(http.StatusPaymentRequired, "billing_error", "Your payment method was declined.")},
			[]string{"billing", "Claude Console"},
			1,
		},
		{
			"no credit",
			[]reply{apiError(http.StatusBadRequest, "invalid_request_error",
				"Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits.")},
			[]string{"credit", "Claude Console"},
			1,
		},
		{"overloaded", []reply{overloaded, overloaded, overloaded}, []string{"overloaded"}, 3},
		{
			"other request error",
			[]reply{apiError(http.StatusBadRequest, "invalid_request_error", "messages.0: bad block")},
			[]string{"400", "messages.0: bad block"},
			1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := newFakeAPI(t, tt.replies...)
			_, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
			require.Error(t, err)
			t.Logf("error: %v", err)
			for _, want := range tt.want {
				assert.Contains(t, err.Error(), want)
			}
			assert.NotContains(t, err.Error(), "\n", "one plain line")
			assert.Equal(t, tt.requests, api.count())
		})
	}
}

func TestRetries(t *testing.T) {
	api := newFakeAPI(t,
		apiError(529, "overloaded_error", "Overloaded"),
		apiError(http.StatusTooManyRequests, "rate_limit_error", "slow down"),
		stream(t, "text.sse"),
	)
	got, err := api.model(Config{}).Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.NoError(t, err)
	assert.Equal(t, "Two page-cache plugins are active.", got.Message.Text)
	assert.Equal(t, 3, api.count())
}

func TestCallTimeout(t *testing.T) {
	api := newFakeAPI(t, reply{hang: true})
	model := api.model(Config{})
	model.timeout = 100 * time.Millisecond

	start := time.Now()
	_, err := model.Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "100ms")
	assert.True(t, errors.Is(err, context.DeadlineExceeded))
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestCallerCancellation(t *testing.T) {
	api := newFakeAPI(t, reply{hang: true})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := api.model(Config{}).Next(ctx, agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled))
}

// readLog is the one tool of TestHistoryBytesNeverChange.
type readLog struct{ calls int }

func (*readLog) Name() string        { return "read_error_log" }
func (*readLog) Description() string { return "Read the PHP error log." }
func (*readLog) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"contains":{"type":"string"},"limit":{"type":"integer"}},"additionalProperties":false}`)
}
func (*readLog) Permission() domain.Permission { return domain.PermissionReadOnly }

func (r *readLog) Execute(context.Context, json.RawMessage) (agent.Result, error) {
	r.calls++
	return agent.Result{Content: "PHP Fatal error in acme-forms/acme-forms.php", Summary: "1 entry"}, nil
}

// The real loop drives four requests: a thinking turn with a call, an empty
// turn that is left out, a turn that falls back partway with a call, and a
// last answer. Every request must repeat the system prompt, the tools and every
// message of the request before it, byte for byte, or Claude rejects the
// thinking blocks and the prompt cache misses.
func TestHistoryBytesNeverChange(t *testing.T) {
	api := newFakeAPI(t,
		stream(t, "thinking_tool_call.sse"),
		events(emptyTurn),
		stream(t, "fallback_midstream.sse"),
		stream(t, "text.sse"),
	)
	tool := &readLog{}
	loop, err := agent.New(agent.Config{
		Model:        api.model(Config{}),
		Tools:        []agent.Tool{tool},
		Approval:     domain.ApprovalReadOnly,
		FinishPrompt: "Submit your report.",
	})
	require.NoError(t, err)

	out := loop.Run(context.Background(), "You investigate WordPress findings.", "Investigate the findings.")
	require.Empty(t, out.Reason)
	require.Equal(t, 4, out.Iterations)
	assert.Equal(t, 2, tool.calls)
	assert.Equal(t, "Two page-cache plugins are active.", out.Text)

	type body struct {
		System   json.RawMessage   `json:"system"`
		Tools    json.RawMessage   `json:"tools"`
		Messages []json.RawMessage `json:"messages"`
	}
	bodies := make([]body, api.count())
	lengths := make([]int, len(bodies))
	for i := range bodies {
		require.NoError(t, json.Unmarshal(api.request(i).body, &bodies[i]))
		lengths[i] = len(bodies[i].Messages)
	}
	// The empty turn is left out, so the finish prompt follows the results.
	assert.Equal(t, []int{1, 3, 4, 6}, lengths)

	for n := 1; n < len(bodies); n++ {
		prev, next := bodies[n-1], bodies[n]
		assert.Equal(t, string(prev.System), string(next.System), "system of request %d", n+1)
		assert.Equal(t, string(prev.Tools), string(next.Tools), "tools of request %d", n+1)
		for i := range prev.Messages {
			assert.Equal(t, string(prev.Messages[i]), string(next.Messages[i]), "request %d, message %d", n+1, i)
		}
	}
	last := bodies[len(bodies)-1].Messages
	assert.Contains(t, string(last[1]), `"signature":"EqQBCgIYAhIMexampleSignatureForTests0=="`)
	assert.Contains(t, string(last[3]), `"text":"Submit your report."`)
	assert.Contains(t, string(last[4]), `"type":"fallback"`)
	assert.Contains(t, string(last[4]), `"signature":"EqQBfallbackModelSignature=="`)
	assert.NotContains(t, string(last[4]), "toolu_01FirstModel", "the declined model's call is left out")
}

// The guard itself: a request to any other host fails before it is sent.
func TestLoopbackOnlyTransport(t *testing.T) {
	isolate(t)
	reached := roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("the request got past the guard")
		return nil, errors.New("reached")
	})
	model := New(Config{Options: []option.RequestOption{
		option.WithBaseURL("https://api.example.invalid"),
		option.WithAPIKey("test-key"),
		option.WithHTTPClient(&http.Client{Transport: loopbackOnly{next: reached}}),
		option.WithMaxRetries(0),
	}})
	_, err := model.Next(context.Background(), agent.Request{Messages: []agent.Message{userText("Hi")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tests may only reach loopback addresses")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEveryFixtureSaysItWasWrittenByHand(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.sse"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		data, err := os.ReadFile(file) //nolint:gosec // A file that Glob found in testdata.
		require.NoError(t, err)
		first, _, _ := strings.Cut(string(data), "\n")
		assert.True(t, strings.HasPrefix(first, ": Written by hand from the documented event format"), file)
	}
}
