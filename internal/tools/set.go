// Package tools holds the tools the audit gives to the model. Each tool
// gathers facts through WP-CLI, HTTP or the filesystem of the site.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// Command is one program to run on the site's host.
type Command struct {
	Argv []string
	// Timeout bounds the command. A tool leaves it zero for 30 seconds.
	Timeout time.Duration
	// MaxOutput caps stdout and stderr, each, in bytes. A tool leaves it zero
	// for 8 MB.
	MaxOutput int64
	// Detached runs the command's local program, ssh or docker, in a process
	// group of its own, so a Ctrl-C at the terminal can't cut it off, and it
	// keeps running if wp-agent is killed, up to its timeout. Only a change
	// that must not stop halfway sets it, with a context that Ctrl-C doesn't
	// end, and the read-only checks right after it, which must report on it:
	// the plugin update and its version check.
	Detached bool
}

// Output is what a command printed.
type Output struct {
	Stdout, Stderr string
	ExitCode       int
}

// Runner runs a command on the site's host. A non-zero exit code is not an
// error: it comes back in Output. Errors are for failures to run at all, such
// as a lost connection or a context that ended.
//
// The Set fills in the limits of a command before a Runner gets it, so Timeout
// and MaxOutput are never zero there.
type Runner interface {
	Run(ctx context.Context, c Command) (Output, error)
}

// Response is the outcome of one HTTP request to the site.
type Response struct {
	URL    string
	Status int
	// RefusedRedirect is set when the site redirects somewhere wp-agent does
	// not follow: another host or port, from https to http, a URL with
	// credentials, outside the site's path or to wp-cron.php. It is the target
	// without credentials, query or fragment, and no request was sent there.
	RefusedRedirect string
	// RefusedReason says why, for example "it goes to another host".
	RefusedReason string
	TTFB, Total   time.Duration
	Header        http.Header
	// Authenticated is true when the request that produced this response
	// carried HTTP Basic Auth. It is false on a redirect that left the
	// hosts the credentials may go to.
	Authenticated bool
}

// Prober sends GET requests to the site. The host comes from the site's
// configuration, never from the caller: only the path varies.
type Prober interface {
	Get(ctx context.Context, path string) (Response, error)
}

// Env is everything the tools need to reach the site.
type Env struct {
	Runner  Runner
	Prober  Prober
	WP      wpcli.Builder
	SiteURL *url.URL
	// ErrorLog is the error log path from the site's configuration, if any.
	ErrorLog string
	// StrictReadOnly leaves out anything that can write, even to caches that
	// WordPress itself refreshes.
	StrictReadOnly bool
}

// Set builds the tools for one site and holds what they share.
//
// Tools run one at a time, so Set caches without locking.
type Set struct {
	env Env

	info *cliInfoData
	// infoErr is why "wp cli info" failed. It is kept for the run, as info is.
	infoErr   error
	wpVersion string
	consts    *wpConstants
	options   []optionEntry
	// codeSearches counts the find_in_code calls of the run.
	codeSearches int
}

// New returns the tools for a site.
func New(env Env) *Set { return &Set{env: env} }

// Baseline returns the tools the audit always runs first, in the order of the
// design's table.
func (s *Set) Baseline() []agent.Tool {
	return []agent.Tool{
		s.siteInfo(), s.coreUpdates(), s.listPlugins(), s.listThemes(),
		s.dbOverview(), s.listCronEvents(), s.readErrorLog(), s.httpCheck(),
	}
}

// provides maps the name of each baseline tool to the kinds of facts it gathers.
var provides = map[string][]domain.FactKind{
	"site_info":          {domain.FactSite},
	"check_core_updates": {domain.FactCoreUpdates},
	"list_plugins":       {domain.FactPlugins, domain.FactPluginBlocks, domain.FactCodeLoad},
	"list_themes":        {domain.FactThemes, domain.FactThemeBlocks},
	"db_overview":        {domain.FactTables, domain.FactOptions},
	"list_cron_events":   {domain.FactCron},
	"read_error_log":     {domain.FactErrorLog},
	"http_check":         {domain.FactHomeResponse, domain.FactHomePage},
}

// Provides returns the kinds of facts that a call of a tool with these
// parameters gathers, or nil when it gathers none: an unknown tool, or
// http_check on any page but the home page. The audit marks these kinds as
// failed when the call fails. The result is a copy.
func Provides(tool string, params json.RawMessage) []domain.FactKind {
	if tool == "http_check" && !requestsHome(params) {
		return nil
	}
	return slices.Clone(provides[tool])
}

// Investigation returns the tools the model uses to dig deeper.
func (s *Set) Investigation() []agent.Tool {
	return []agent.Tool{s.listAutoloadedOptions(), s.findInCode()}
}

// Mutating returns the tools that can change the site. Only ask offers them,
// and only when --approval allows it: audit never does. Each call returns new
// tools, which keep what they showed for approval.
func (s *Set) Mutating() []agent.Tool { return []agent.Tool{s.updatePlugin()} }

// cliInfoData is the part of "wp cli info" the audit uses.
type cliInfoData struct {
	WPCLIVersion string `json:"wp_cli_version"`
	PHPVersion   string `json:"php_version"`
	PHPBinary    string `json:"php_binary_path"`
}

// cliInfo returns the output of "wp cli info". The first answer is kept for
// the run, and so is a failure: every tool that loads WordPress needs it
// first, and would otherwise run it again over SSH only to fail the same way.
// Two failures are not kept. A timeout may not happen again on a slow host, so
// the next tool tries again. A failure because ctx ended says nothing about
// WP-CLI.
func (s *Set) cliInfo(ctx context.Context) (cliInfoData, error) {
	switch {
	case s.info != nil:
		return *s.info, nil
	case s.infoErr != nil:
		return cliInfoData{}, s.infoErr
	}
	info, err := s.readCLIInfo(ctx)
	if err != nil {
		if ctx.Err() == nil && domain.KindOf(err) != domain.KindTimeout {
			s.infoErr = err
		}
		return cliInfoData{}, err
	}
	s.info = &info
	return info, nil
}

// readCLIInfo runs "wp cli info".
func (s *Set) readCLIInfo(ctx context.Context) (cliInfoData, error) {
	out, err := s.run(ctx, Command{Argv: s.env.WP.Args(false, "cli", "info")})
	if err != nil {
		return cliInfoData{}, err
	}
	return wpcli.Decode[cliInfoData](out.Stdout)
}

// minCLIContextVersion is the first WP-CLI that takes --context.
const minCLIContextVersion = "2.6"

// unknownContextError says why --strict-read-only loads no WordPress when the
// WP-CLI version can't be read: without --context=cli, WP-CLI 3.0 would log in
// an administrator. It is a failure, so the audit marks the tool's facts as
// failed: denied would mean that the call read nothing and could be made again.
func unknownContextError() error {
	return &domain.ToolError{
		Kind: domain.KindFailed,
		Message: "The WP-CLI version can't be read, so wp-agent can't tell whether it supports --context=cli, " +
			"and --strict-read-only doesn't load WordPress without it.",
	}
}

// wp returns the builder for the WP-CLI commands that load WordPress. They
// run in WP-CLI's cli context when WP-CLI takes --context, which "wp cli
// info" tells. A version that can't be read gets no flag, except under
// --strict-read-only, which then fails instead. Only "cli info", "core
// version" and "config list" run before WordPress loads, so they can use
// s.env.WP.
func (s *Set) wp(ctx context.Context) (wpcli.Builder, error) {
	info, err := s.cliInfo(ctx)
	if err != nil {
		return wpcli.Builder{}, withStep("read the WP-CLI information", err)
	}
	// AtLeast is false for a version it can't read, and true for 0 or more.
	if s.env.StrictReadOnly && !wpcli.AtLeast(info.WPCLIVersion, "0") {
		return wpcli.Builder{}, unknownContextError()
	}
	b := s.env.WP
	b.CLIContext = wpcli.AtLeast(info.WPCLIVersion, minCLIContextVersion)
	return b, nil
}

// coreVersion returns the WordPress version that "wp core version" prints. The
// first success is kept.
func (s *Set) coreVersion(ctx context.Context) (string, error) {
	if s.wpVersion != "" {
		return s.wpVersion, nil
	}
	out, err := s.run(ctx, Command{Argv: s.env.WP.CoreVersion()})
	if err != nil {
		return "", err
	}
	v, err := wpcli.ParseVersion(out.Stdout)
	if err != nil {
		return "", err
	}
	s.wpVersion = v
	return v, nil
}

// configNames are the constants the audit reads. Database credentials, keys
// and salts are never on the list.
var configNames = []string{"WP_DEBUG", "WP_DEBUG_LOG", "WP_DEBUG_DISPLAY", "WP_CONTENT_DIR", "MULTISITE", "table_prefix"}

type configEntry struct {
	Name  string      `json:"name"`
	Value configValue `json:"value"`
}

// configValue is a constant from wp-config.php. WP-CLI prints it as a JSON
// boolean, number or string.
type configValue struct {
	raw json.RawMessage
}

// UnmarshalJSON keeps the raw value.
func (v *configValue) UnmarshalJSON(b []byte) error {
	v.raw = append(v.raw[:0], b...)
	return nil
}

// isString reports whether WP-CLI printed the value as a JSON string.
func (v configValue) isString() bool { return bytes.HasPrefix(v.raw, []byte(`"`)) }

// IsTrue reports whether PHP would treat the constant as enabled: true, 1 or
// a string that is "1" or "true".
func (v configValue) IsTrue() bool {
	var b bool
	if json.Unmarshal(v.raw, &b) == nil {
		return b
	}
	var n float64
	if json.Unmarshal(v.raw, &n) == nil {
		return n != 0
	}
	switch strings.ToLower(v.String()) {
	case "1", "true":
		return true
	}
	return false
}

// String returns the value as text. Booleans and numbers use their JSON form.
func (v configValue) String() string {
	var s string
	if json.Unmarshal(v.raw, &s) == nil {
		return s
	}
	if string(v.raw) == "null" {
		return ""
	}
	return string(v.raw)
}

// wpConstants are the wp-config.php constants the audit reads.
type wpConstants struct {
	values map[string]configValue
}

func newWPConstants(entries []configEntry) wpConstants {
	c := wpConstants{values: make(map[string]configValue, len(entries))}
	for _, e := range entries {
		c.values[e.Name] = e.Value
	}
	return c
}

// Get returns a constant. One that is not defined reads as false and "".
func (c wpConstants) Get(name string) configValue { return c.values[name] }

// Has reports whether wp-config.php defines the constant.
func (c wpConstants) Has(name string) bool {
	_, ok := c.values[name]
	return ok
}

// constants reads the fixed list of constants. The first success is kept.
func (s *Set) constants(ctx context.Context) (wpConstants, error) {
	if s.consts != nil {
		return *s.consts, nil
	}
	sub := append([]string{"config", "list"}, configNames...)
	out, err := s.run(ctx, Command{Argv: s.env.WP.Args(false, append(sub, "--strict")...)})
	if err != nil {
		return wpConstants{}, err
	}
	entries, err := wpcli.Decode[[]configEntry](out.Stdout)
	if err != nil {
		return wpConstants{}, err
	}
	c := newWPConstants(entries)
	s.consts = &c
	return c, nil
}

// contentDir returns the content directory: WP_CONTENT_DIR when defined,
// otherwise wp-content inside the WordPress directory.
func (s *Set) contentDir(ctx context.Context) (string, error) {
	c, err := s.constants(ctx)
	if err != nil {
		return "", err
	}
	if dir := c.Get("WP_CONTENT_DIR").String(); dir != "" {
		return dir, nil
	}
	return path.Join(s.env.WP.Path, "wp-content"), nil
}

// WordPressVersion runs "wp core version", which proves that WP-CLI runs and
// that WordPress is at the configured path, and returns the version. It only
// reads: it is what init tests a connection with.
func (s *Set) WordPressVersion(ctx context.Context) (string, error) {
	v, err := s.coreVersion(ctx)
	if err != nil {
		return "", withStep("read the WordPress version", err)
	}
	return v, nil
}
