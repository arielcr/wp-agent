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
			got, err := decodeParams[params](json.RawMessage(tt.raw))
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
