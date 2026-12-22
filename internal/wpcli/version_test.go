package wpcli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/wpcli"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "7.2\n", want: "7.2"},
		{in: "6.8.1", want: "6.8.1"},
		{in: "7.0-beta2\n", want: "7.0-beta2"},
		{in: "7.3-alpha-61234\n", want: "7.3-alpha-61234"},
		{in: "7.3-alpha-61234-src\n", want: "7.3-alpha-61234-src"},
		{in: "PHP Notice: x\n6.8.1\n\n", want: "6.8.1"},
		{in: "", wantErr: true},
		{in: "Error: nope", wantErr: true},
		{in: "6.8.1 extra", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := wpcli.ParseVersion(tt.in)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAtLeast(t *testing.T) {
	tests := []struct {
		version, minimum string
		want             bool
	}{
		{"2.12.0", "2.12", true},
		{"2.12", "2.12.0", true},
		{"2.10.0", "2.12", false},
		{"3.0.1", "2.12", true},
		{"2.9.9", "2.12", false},
		{"2.12.1", "2.12.2", false},
		{"2.12.0-beta1", "2.12", true},
		{"3.1.0-alpha-1a2b3c4", "2.6", true},
		{"2.5.0-alpha-1a2b3c4", "2.6", false},
		{"7.3-alpha-61234-src", "7.3", true},
		{"3.1.0-", "2.6", false},
		{"junk", "2.12", false},
		{"", "2.12", false},
	}
	for _, tt := range tests {
		t.Run(tt.version+">="+tt.minimum, func(t *testing.T) {
			assert.Equal(t, tt.want, wpcli.AtLeast(tt.version, tt.minimum))
		})
	}
}
