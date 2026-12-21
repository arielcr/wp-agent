package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestUsageBillable(t *testing.T) {
	u := domain.Usage{Input: 10, Output: 5, CacheRead: 100, CacheWrite: 3}
	assert.EqualValues(t, 18, u.Billable())
}
