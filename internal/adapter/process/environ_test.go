package process

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestEnvironOnWindows runs on any system: Windows compares the names of
// variables without case, so anthropic_api_key is the API key there.
func TestEnvironOnWindows(t *testing.T) {
	vars := []string{
		"anthropic_api_key=sk-ant-example-key", "Wp_Agent_Model=x", "acme_password=example-password",
		"ACME_UNRELATED=kept", "Path=C:\\Windows", "=C:=C:\\",
	}
	hide := []string{"ACME_PASSWORD"}

	assert.Equal(t, []string{"ACME_UNRELATED=kept", "Path=C:\\Windows", "=C:=C:\\"}, environ(vars, hide, true), "Windows")
	assert.Equal(t, vars, environ(vars, hide, false), "elsewhere these are other variables")
}
