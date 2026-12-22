package anthropic

import (
	"os"

	"github.com/anthropics/anthropic-sdk-go/v2/config"
)

// HasCredentials reports whether the SDK's default chain finds a credential,
// so a run can stop before it does any work. It follows the chain's order:
// ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN, the profile that ANTHROPIC_PROFILE
// names, the federation variables, then the profile that `ant auth login`
// saved.
//
// It checks only that each variable is set and that a profile's config file
// loads, with the SDK's own loader. It never reads a credential, a key or a
// token, and prints nothing. The SDK's own error when nothing is found spans
// several lines and names local paths, so the caller words its own.
func HasCredentials() bool {
	if set("ANTHROPIC_API_KEY") || set("ANTHROPIC_AUTH_TOKEN") {
		return true
	}
	if profile := os.Getenv("ANTHROPIC_PROFILE"); profile != "" {
		// The user chose it, so the SDK doesn't fall back to another source.
		_, err := config.LoadProfile(config.DefaultDir(), profile)
		return err == nil
	}
	if federation() {
		return true
	}
	_, err := config.LoadConfig()
	return err == nil
}

// set reports whether an environment variable has a value.
func set(name string) bool { return os.Getenv(name) != "" }

// federation reports whether the variables of workload identity federation are
// complete, as the SDK tests them: the rule and organization IDs are set, even
// if empty, and an identity token or its file is given.
func federation() bool {
	_, rule := os.LookupEnv("ANTHROPIC_FEDERATION_RULE_ID")
	_, org := os.LookupEnv("ANTHROPIC_ORGANIZATION_ID")
	return rule && org && (set("ANTHROPIC_IDENTITY_TOKEN_FILE") || set("ANTHROPIC_IDENTITY_TOKEN"))
}
