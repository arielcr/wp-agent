package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidSSHHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"example-staging", true},
		{"example.com", true},
		{"deploy@example.com", true},
		{"first.last+tag@host_1.example.com", true},
		{"deploy@2001:db8::1", true},
		{"a", true},

		{"", false},
		{"-oProxyCommand=id", false},
		{"--", false},
		{"a b", false},
		{"a\tb", false},
		{"a\nb", false},
		{"a\x01b", false},
		{"a\u00a0b", false},
		{"user@-oProxyCommand=x", false},
		{"u@-h", false},
		{"-u@host", false},
		{"$(id)", false},
		{"`id`", false},
		{"x;id", false},
		{"h;x", false},
		{"a|b", false},
		{"é", false},
		{"user@é", false},
		{"user@", false},
		{"@host", false},
		{"user@a%h", false},
		{"a'b", false},
		{`a"b`, false},
		{`a\b`, false},
		{"a*", false},
		{"host/x", false},
		{"ssh://h", false},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			assert.Equal(t, tt.want, ValidSSHHost(tt.host))
		})
	}
}
