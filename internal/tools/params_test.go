package tools

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestDecodeParams(t *testing.T) {
	type params struct {
		Path string `json:"path"`
	}
	tests := []struct {
		name    string
		raw     string
		want    params
		wantErr string
	}{
		{name: "object", raw: `{"path":"/a"}`, want: params{Path: "/a"}},
		{name: "empty object", raw: `{}`},
		{name: "no input", raw: ``},
		{name: "null", raw: `null`},
		{name: "unknown field", raw: `{"path":"/","host":"evil"}`, wantErr: `unknown parameter "host"`},
		{name: "wrong type", raw: `{"path":5}`, wantErr: `parameter "path" must be of type string, not number`},
		{name: "not an object", raw: `[1]`, wantErr: "must be a JSON object"},
		{name: "trailing data", raw: `{} {}`, wantErr: "nothing after it"},
		{name: "broken", raw: `{"path":`, wantErr: "not valid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeParams[params](json.RawMessage(tt.raw))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestDecodeParamsKeysMatchExactly: a key must be a field's JSON name, in the
// same case, and appear once, at any depth. encoding/json would otherwise take
// "PLUGIN" for "plugin" and keep the last of two keys, so what a tool checked
// could differ from what the model, the question and the record showed.
func TestDecodeParamsKeysMatchExactly(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}
	type params struct {
		Plugin string            `json:"plugin"`
		Items  []item            `json:"items"`
		Labels map[string]string `json:"labels"`
		Plain  string
		Hidden string `json:"-"`
	}
	tests := []struct {
		name, raw, wantErr string
	}{
		{"a key in another case", `{"plugin":"a","PLUGIN":"b"}`, `unknown parameter "PLUGIN": parameter names match exactly, and this one is "plugin"`},
		{"only a key in another case", `{"Plugin":"b"}`, `unknown parameter "Plugin": parameter names match exactly, and this one is "plugin"`},
		{"a key twice", `{"plugin":"a","plugin":"b"}`, `parameter "plugin" appears more than once`},
		{"a key twice, through an escape", `{"plugin":"a","plugi\u006e":"b"}`, `parameter "plugin" appears more than once`},
		{"a nested key in another case", `{"items":[{"name":"a"},{"NAME":"b"}]}`, `unknown parameter "NAME": parameter names match exactly, and this one is "name"`},
		{"a nested key twice", `{"items":[{"name":"a","name":"b"}]}`, `parameter "name" appears more than once`},
		{"a map key twice", `{"labels":{"a":"x","a":"y"}}`, `parameter "a" appears more than once`},
		{"a field without a tag, in another case", `{"plain":"x"}`, `unknown parameter "plain": parameter names match exactly, and this one is "Plain"`},
		{"a field tagged out", `{"Hidden":"x"}`, `unknown parameter "Hidden"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeParams[params](json.RawMessage(tt.raw))
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.EqualError(t, err, tt.wantErr)
		})
	}

	got, err := DecodeParams[params](json.RawMessage(`{"plugin":"a","items":[{"name":"x"}],"labels":{"A":"1","a":"2"},"Plain":"p"}`))
	require.NoError(t, err)
	assert.Equal(t, params{Plugin: "a", Items: []item{{Name: "x"}}, Labels: map[string]string{"A": "1", "a": "2"}, Plain: "p"}, got,
		"exact names decode, and map keys that differ only in case are two keys")
}
