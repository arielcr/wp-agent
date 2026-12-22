package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/arielcr/wp-agent/internal/adapter/anthropic"
	"github.com/arielcr/wp-agent/internal/adapter/dockerexec"
	"github.com/arielcr/wp-agent/internal/adapter/httpprobe"
	"github.com/arielcr/wp-agent/internal/adapter/sshexec"
	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/config"
	"github.com/arielcr/wp-agent/internal/tools"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// connection runs commands on a site's host, between Open and Close.
type connection interface {
	tools.Runner
	Open(ctx context.Context) error
	Close() error
	// HasTimeout reports whether the host itself stops a command that runs too
	// long.
	HasTimeout() bool
}

// wire builds the tools for a site and the connection they use, which is not
// open yet. It reads the site's credentials from the environment. This is the
// only place that knows the adapters.
func wire(site config.Site, strictReadOnly bool) (connection, *tools.Set, error) {
	username, password, err := site.Credentials()
	if err != nil {
		return nil, nil, err
	}
	var auth *httpprobe.BasicAuth
	if site.HTTPAuth != nil {
		auth = &httpprobe.BasicAuth{Username: username, Password: password}
	}
	siteURL, err := url.Parse(site.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("site %q: %w", site.Name, err)
	}

	// The program that connects to the site doesn't get the variables of its
	// HTTP credentials.
	var secretEnv []string
	if site.HTTPAuth != nil {
		secretEnv = []string{site.HTTPAuth.UsernameEnv, site.HTTPAuth.PasswordEnv}
	}
	var conn connection
	switch site.Transport {
	case config.TransportSSH:
		conn = sshexec.New(site.SSH.Host, secretEnv)
	case config.TransportDocker:
		conn = dockerexec.New(site.Docker.Container, secretEnv)
	default:
		return nil, nil, fmt.Errorf("site %q: unknown transport %q", site.Name, site.Transport)
	}
	set := tools.New(tools.Env{
		Runner:         conn,
		Prober:         httpprobe.New(siteURL, auth, "wp-agent/"+version()),
		WP:             wpcli.Builder{Bin: site.WPPath, Path: site.Path},
		SiteURL:        siteURL,
		ErrorLog:       site.ErrorLog,
		StrictReadOnly: strictReadOnly,
	})
	return conn, set, nil
}

// errNoCredentials is what a run says when the SDK would find no credential.
// The SDK's own error spans several lines and names local paths, so this one
// line replaces it. A command that can run without a model adds how, in hint.
func errNoCredentials(hint string) error {
	msg := "no Claude API credentials were found. Set ANTHROPIC_API_KEY, or sign in with `ant auth login`."
	if hint != "" {
		msg += " " + hint
	}
	return errors.New(msg)
}

// newModel returns the Claude model of the investigation. It sends nothing,
// and fails at once when no credential can be found, so that a run doesn't
// connect to the site only to find out later. hint is for errNoCredentials.
func newModel(m config.Model, hint string) (agent.Model, error) {
	if !anthropic.HasCredentials() {
		return nil, errNoCredentials(hint)
	}
	return anthropic.New(anthropic.Config{Model: m.Name, Effort: m.Effort}), nil
}
