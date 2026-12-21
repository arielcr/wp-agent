package domain_test

import (
	"encoding/json"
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
