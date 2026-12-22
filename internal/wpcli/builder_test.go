package wpcli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arielcr/wp-agent/internal/wpcli"
)

func TestArgs(t *testing.T) {
	b := wpcli.Builder{Bin: "wp", Path: "/srv/my site"}
	assert.Equal(t, []string{
		"wp", "--path=/srv/my site", "--no-color", "--skip-plugins", "--skip-themes",
		"cron", "event", "list", "--format=json",
	}, b.Args(false, "cron", "event", "list"))

	loaded := b.Args(true, "plugin", "list")
	assert.NotContains(t, loaded, "--skip-plugins")
	assert.NotContains(t, loaded, "--skip-themes")
	assert.Equal(t, "--format=json", loaded[len(loaded)-1])
}

func TestArgsCLIContext(t *testing.T) {
	b := wpcli.Builder{Bin: "wp", Path: "/srv/site", CLIContext: true}
	assert.Equal(t, []string{
		"wp", "--path=/srv/site", "--no-color", "--context=cli", "--skip-plugins", "--skip-themes",
		"cron", "event", "list", "--format=json",
	}, b.Args(false, "cron", "event", "list"))
	assert.Equal(t, []string{"wp", "--path=/srv/site", "--no-color", "--context=cli", "plugin", "list", "--format=json"},
		b.Args(true, "plugin", "list"))

	b.CLIContext = false
	assert.NotContains(t, b.Args(true, "plugin", "list"), "--context=cli")
}

func TestArgsDefaultBin(t *testing.T) {
	b := wpcli.Builder{Path: "/srv/site"}
	assert.Equal(t, "wp", b.Args(false, "cli", "info")[0])
	assert.Equal(t, "wp", b.CoreVersion()[0])

	b.Bin = "/opt/bin/wp"
	assert.Equal(t, "/opt/bin/wp", b.Args(false, "cli", "info")[0])
}

func TestCoreVersion(t *testing.T) {
	b := wpcli.Builder{Path: "/srv/site"}
	assert.Equal(t, []string{
		"wp", "--path=/srv/site", "--no-color", "--skip-plugins", "--skip-themes",
		"core", "version",
	}, b.CoreVersion())
}
