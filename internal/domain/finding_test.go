package domain_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func TestSeverityText(t *testing.T) {
	for _, name := range []string{"info", "warning", "critical"} {
		sev, err := domain.ParseSeverity(name)
		require.NoError(t, err)
		assert.Equal(t, name, sev.String())
	}
	assert.Equal(t, domain.Severity(1), domain.SeverityInfo)

	_, err := domain.ParseSeverity("high")
	assert.Error(t, err)
}

func TestSeverityMarshalsAsText(t *testing.T) {
	out, err := json.Marshal(domain.Finding{ID: "a", Severity: domain.SeverityCritical})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"severity":"critical"`)
}

func TestKindOf(t *testing.T) {
	te := &domain.ToolError{Kind: domain.KindTimeout, Message: "too slow"}
	assert.Equal(t, domain.KindTimeout, domain.KindOf(te))
	assert.Equal(t, domain.KindTimeout, domain.KindOf(fmt.Errorf("wrap: %w", te)))
	assert.Equal(t, domain.KindFailed, domain.KindOf(errors.New("plain")))
	assert.Equal(t, domain.ErrorKind(""), domain.KindOf(nil))
}

func TestToolErrorMessage(t *testing.T) {
	cause := errors.New("exit 255")
	te := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh dropped", Err: cause}
	assert.Equal(t, "ssh dropped: exit 255", te.Error())
	assert.ErrorIs(t, te, cause)
	assert.Equal(t, "ssh dropped", (&domain.ToolError{Message: "ssh dropped"}).Error())
}

func TestApprovalText(t *testing.T) {
	assert.Equal(t, domain.ApprovalReadOnly, domain.Approval(0))
	assert.Equal(t, "read-only", domain.ApprovalReadOnly.String())
	assert.Equal(t, "confirm", domain.ApprovalConfirm.String())
	assert.Equal(t, "auto", domain.ApprovalAuto.String())
}

func TestUsageBillable(t *testing.T) {
	u := domain.Usage{Input: 10, Output: 5, CacheRead: 100, CacheWrite: 3}
	assert.EqualValues(t, 18, u.Billable())
}
