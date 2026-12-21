package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestApprovalText(t *testing.T) {
	assert.Equal(t, domain.ApprovalReadOnly, domain.Approval(0))
	assert.Equal(t, "read-only", domain.ApprovalReadOnly.String())
	assert.Equal(t, "confirm", domain.ApprovalConfirm.String())
	assert.Equal(t, "auto", domain.ApprovalAuto.String())
}
