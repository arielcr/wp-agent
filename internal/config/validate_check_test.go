package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The Check functions are what the loader says about a site, one answer at a
// time: init asks with them.
func TestCheckFunctions(t *testing.T) {
	tests := []struct {
		name  string
		check func() string
		want  string // "" when valid
	}{
		{"name", func() string { return CheckSiteName("acme") }, ""},
		{"name starts with a dash", func() string { return CheckSiteName("-acme") }, "the name must start"},
		{"name is empty", func() string { return CheckSiteName("") }, "the name must start"},
		{"ssh alias", func() string { return CheckSSHHost("example-staging") }, ""},
		{"ssh user and host", func() string { return CheckSSHHost("deploy@example.com") }, ""},
		{"ssh host empty", func() string { return CheckSSHHost("") }, "ssh.host is required"},
		{"ssh host with a space", func() string { return CheckSSHHost("a b") }, "ssh.host"},
		{"ssh host option", func() string { return CheckSSHHost("-oProxyCommand=x") }, "ssh.host"},
		{"container", func() string { return CheckContainer("wp-agent-demo-cli") }, ""},
		{"container empty", func() string { return CheckContainer("") }, "docker.container is required"},
		{"container bad", func() string { return CheckContainer("a b") }, "docker.container"},
		{"path", func() string { return CheckWordPressPath("/var/www/html") }, ""},
		{"path empty", func() string { return CheckWordPressPath("") }, "path is required"},
		{"path relative", func() string { return CheckWordPressPath("www") }, "absolute path"},
		{"url", func() string { return CheckURL("https://example.com") }, ""},
		{"url empty", func() string { return CheckURL("") }, "url is required"},
		{"url scheme", func() string { return CheckURL("ftp://example.com") }, "http or https"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.check()
			if tc.want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Contains(t, got, tc.want)
		})
	}
}

func TestGlobalPath(t *testing.T) {
	xdg := t.TempDir()

	got, err := GlobalPath(func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return xdg
		}
		return ""
	})

	assert.NoError(t, err)
	assert.Equal(t, filepath.Join(xdg, "wp-agent", "config.yaml"), got)
}
