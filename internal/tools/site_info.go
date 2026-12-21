package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

// siteInfo is the site_info tool.
type siteInfo struct{ set *Set }

func (s *Set) siteInfo() *siteInfo { return &siteInfo{set: s} }

func (*siteInfo) Name() string { return "site_info" }

func (*siteInfo) Description() string {
	return "Report the WordPress version, the PHP version WP-CLI runs with, the WP-CLI version, the active theme, " +
		"the content directory, whether the site is a multisite and the debug settings " +
		"(WP_DEBUG, WP_DEBUG_LOG, WP_DEBUG_DISPLAY). Takes no parameters."
}

func (*siteInfo) Schema() json.RawMessage { return emptySchema() }

func (*siteInfo) Permission() domain.Permission { return domain.PermissionReadOnly }

// themeRow is the part of a "wp theme list" row that site_info uses.
type themeRow struct {
	Name string `json:"name"`
}

// Execute implements agent.Tool. If any of its commands fails, it fails.
func (t *siteInfo) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if err := noParams(raw); err != nil {
		return agent.Result{}, err
	}
	s := t.set

	out, err := s.run(ctx, Command{Argv: s.env.WP.CoreVersion()})
	if err != nil {
		return agent.Result{}, withStep("read the WordPress version", err)
	}
	wp, err := wpcli.ParseVersion(out.Stdout)
	if err != nil {
		return agent.Result{}, withStep("read the WordPress version", err)
	}
	info, err := s.cliInfo(ctx)
	if err != nil {
		return agent.Result{}, withStep("read the WP-CLI information", err)
	}
	consts, err := s.constants(ctx)
	if err != nil {
		return agent.Result{}, withStep("read wp-config.php constants", err)
	}
	dir, err := s.contentDir(ctx)
	if err != nil {
		return agent.Result{}, withStep("read wp-config.php constants", err)
	}
	theme, err := t.activeTheme(ctx)
	if err != nil {
		return agent.Result{}, withStep("read the active theme", err)
	}

	logOn, logPath := debugLog(consts)
	debug := consts.Get("WP_DEBUG").IsTrue()
	site := domain.SiteFacts{
		WPVersion:    wp,
		PHPVersion:   info.PHPVersion,
		WPCLIVersion: info.WPCLIVersion,
		Theme:        theme,
		DebugLogPath: logPath,
		ContentDir:   dir,
		Multisite:    consts.Get("MULTISITE").IsTrue(),
		Debug:        debug,
		// WordPress shows errors unless WP_DEBUG_DISPLAY says otherwise.
		DebugDisplay: debug && (!consts.Has("WP_DEBUG_DISPLAY") || consts.Get("WP_DEBUG_DISPLAY").IsTrue()),
		DebugLog:     logOn,
	}
	facts := domain.Facts{Site: &site}
	if site.Multisite {
		facts.Notices = []string{"The site is a multisite network: only its main site is audited."}
	}
	return agent.Result{
		Content: siteContent(site),
		Summary: fmt.Sprintf("WordPress %s, PHP %s, WP-CLI %s", site.WPVersion, site.PHPVersion, site.WPCLIVersion),
		Facts:   facts,
	}, nil
}

// activeTheme returns the name of the active theme, or "" if there is none.
// The command never checks for updates.
func (t *siteInfo) activeTheme(ctx context.Context) (string, error) {
	argv := t.set.env.WP.Args(false, "theme", "list", "--status=active", "--skip-update-check")
	out, err := t.set.run(ctx, Command{Argv: argv})
	if err != nil {
		return "", err
	}
	rows, err := wpcli.Decode[[]themeRow](out.Stdout)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0].Name, nil
}

// debugLog interprets WP_DEBUG_LOG the way WordPress does: true, 1, "true" and
// "1" mean the default file, any other non-empty string is the path, and
// false, 0, "", "0" and undefined mean off.
func debugLog(c wpConstants) (on bool, path string) {
	v := c.Get("WP_DEBUG_LOG")
	if !v.isString() {
		return v.IsTrue(), ""
	}
	switch s := v.String(); strings.ToLower(s) {
	case "", "0":
		return false, ""
	case "true", "1":
		return true, ""
	default:
		return true, s
	}
}

func siteContent(f domain.SiteFacts) string {
	var b strings.Builder
	fmt.Fprintf(&b, "WordPress %s\n", f.WPVersion)
	fmt.Fprintf(&b, "PHP %s (the version WP-CLI runs with, which can differ from the web server's)\n", f.PHPVersion)
	fmt.Fprintf(&b, "WP-CLI %s\n", f.WPCLIVersion)
	theme := f.Theme
	if theme == "" {
		theme = "none"
	}
	fmt.Fprintf(&b, "Active theme: %s\n", theme)
	fmt.Fprintf(&b, "Content directory: %s\n", f.ContentDir)
	if f.Multisite {
		b.WriteString("Multisite: yes. Only the main site is audited.\n")
	} else {
		b.WriteString("Multisite: no\n")
	}
	if f.Debug {
		b.WriteString("WP_DEBUG is on")
		if f.DebugDisplay {
			b.WriteString(", and errors are shown on pages")
		}
		b.WriteString(".\n")
	} else {
		b.WriteString("WP_DEBUG is off.\n")
	}
	switch {
	case f.DebugLogPath != "":
		relative := ""
		if !path.IsAbs(f.DebugLogPath) {
			relative = " (a relative path)"
		}
		fmt.Fprintf(&b, "WP_DEBUG_LOG is on and writes to %s%s.\n", f.DebugLogPath, relative)
	case f.DebugLog:
		b.WriteString("WP_DEBUG_LOG is on and writes to the default file (wp-content/debug.log).\n")
	default:
		b.WriteString("WP_DEBUG_LOG is off.\n")
	}
	return b.String()
}
