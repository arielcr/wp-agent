package domain

import (
	"net/textproto"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHeaderListsAreCanonicalAndUnique(t *testing.T) {
	for name, list := range map[string][]string{
		"CacheStatusHeaders":       CacheStatusHeaders,
		"CacheHeaders":             CacheHeaders,
		"SecurityHeaders":          SecurityHeaders,
		"SecurityHeadersCollected": SecurityHeadersCollected,
	} {
		seen := map[string]bool{}
		for _, h := range list {
			assert.Equal(t, textproto.CanonicalMIMEHeaderKey(h), h, "%s: %s is not canonical", name, h)
			assert.False(t, seen[h], "%s: %s is listed twice", name, h)
			seen[h] = true
		}
	}
	for _, h := range CacheStatusHeaders {
		assert.True(t, slices.Contains(CacheHeaders, h), "%s missing from CacheHeaders", h)
	}
}
