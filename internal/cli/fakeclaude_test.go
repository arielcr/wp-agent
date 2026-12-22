package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// fakeClaude is a local stand-in for the Messages API, so the command runs
// with the real adapter and no test reaches the real API, which bills its
// owner. It hides the machine's credentials from the SDK, then points it at
// the fake with a fake key, through the variables the SDK reads.
type fakeClaude struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	replies []string
	bodies  [][]byte
}

func newFakeClaude(t *testing.T, replies ...string) *fakeClaude {
	t.Helper()
	testenv.IsolateAnthropic(t)
	f := &fakeClaude{t: t, replies: replies}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	t.Setenv("ANTHROPIC_BASE_URL", f.srv.URL)
	return f
}

func (f *fakeClaude) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read the request: %v", err)
	}
	if r.Header.Get("Authorization") != "Bearer test-key" && r.Header.Get("X-Api-Key") != "test-key" {
		f.t.Error("the request doesn't carry the fake key")
	}
	f.mu.Lock()
	f.bodies = append(f.bodies, body)
	n := len(f.bodies)
	f.mu.Unlock()
	if r.URL.Path != "/v1/messages" || n > len(f.replies) {
		f.t.Errorf("unexpected request %d to %s", n, r.URL.Path)
		http.Error(w, "unexpected request", http.StatusTeapot)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, f.replies[n-1])
}

// count returns how many requests the fake got.
func (f *fakeClaude) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

// request decodes request i.
func (f *fakeClaude) request(i int) apiRequest {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Greater(f.t, len(f.bodies), i, "request %d was not sent", i)
	var req apiRequest
	require.NoError(f.t, json.Unmarshal(f.bodies[i], &req))
	return req
}

// apiRequest is the part of a Messages API request the tests read.
type apiRequest struct {
	Model     string `json:"model"`
	MaxTokens int64  `json:"max_tokens"`
	System    []struct {
		Text string `json:"text"`
	} `json:"system"`
	Tools []struct {
		Name        string         `json:"name"`
		Strict      bool           `json:"strict"`
		InputSchema map[string]any `json:"input_schema"`
	} `json:"tools"`
	Messages []struct {
		Role    string            `json:"role"`
		Content []json.RawMessage `json:"content"`
	} `json:"messages"`
}

// toolUse is the event stream of an answer that calls one tool, written from
// the documented event format.
func toolUse(id int, name, input string) string {
	partial, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf(`event: message_start
data: {"type":"message_start","message":{"id":"msg_%[1]d","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":4000,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_%[1]d","name":%[2]q,"input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%[3]s}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":150}}

event: message_stop
data: {"type":"message_stop"}

`, id, name, partial)
}

// spending is the event stream of an answer that calls list_plugins and uses
// the given new input, written to the cache, and output. Answer id reads
// 8,000 tokens from the cache for each answer before it.
func spending(id, cacheWrite, output int) string {
	return fmt.Sprintf(`event: message_start
data: {"type":"message_start","message":{"id":"msg_%[1]d","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"cache_creation_input_tokens":%[2]d,"cache_read_input_tokens":%[3]d,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_%[1]d","name":"list_plugins","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":%[4]d}}

event: message_stop
data: {"type":"message_stop"}

`, id, cacheWrite, (id-1)*8_000, output)
}

// refusal is the event stream of an answer that the model declined.
func refusal(id int) string {
	return fmt.Sprintf(`event: message_start
data: {"type":"message_start","message":{"id":"msg_%d","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":4000,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":1}}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"refusal","stop_sequence":null},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`, id)
}
