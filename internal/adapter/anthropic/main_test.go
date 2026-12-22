package anthropic

import (
	"os"
	"testing"

	"github.com/arielcr/wp-agent/internal/testenv"
)

// TestMain runs the tests without the machine's Claude credentials, so none
// can find a key or an `ant auth login` profile and bill its owner.
func TestMain(m *testing.M) { os.Exit(testenv.IsolateAnthropicMain(m)) }
