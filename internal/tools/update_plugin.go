package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

const (
	// updateTimeout bounds "wp plugin update", which downloads and unpacks the
	// plugin.
	updateTimeout = 5 * time.Minute
	// updateMargin is how much longer the update's own context lasts than its
	// command's timeout, so the runner's timeout, which also stops the command
	// on the host, comes first.
	updateMargin = 30 * time.Second
	// checkTimeout bounds each check after the update, which runs whatever
	// happened to the run.
	checkTimeout = time.Minute
	// maxSlug and maxVersion cap a plugin's name and versions, in characters,
	// so the prompt shows the whole description.
	maxSlug    = 80
	maxVersion = 20
	// maxShownPath caps the site's path in the restore command, in bytes.
	maxShownPath = 100
)

// plainPath is a site's path that the restore command can show as it is, safe
// to paste into a shell: an absolute path of letters, digits, dots, hyphens,
// underscores and slashes.
var plainPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]*$`)

// slugPattern is a plugin's name as "wp plugin list" prints it: its directory,
// or its file without ".php" for a plugin of one file. It never starts with
// "-", which WP-CLI would read as an option, and has no path separator, space
// or character that a shell treats specially, since it goes into the command
// the user may paste to go back.
var slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// updatePlugin is the update_plugin tool, the one tool that changes the site.
// Describe shows the user what a call would install, and Execute installs only
// that: the versions it showed are kept for each plugin until Execute.
type updatePlugin struct {
	set *Set
	// shown holds the update that Describe showed for each plugin.
	shown map[string]pluginUpdate
}

func (s *Set) updatePlugin() *updatePlugin {
	return &updatePlugin{set: s, shown: map[string]pluginUpdate{}}
}

type updatePluginParams struct {
	Plugin string `json:"plugin"`
}

// pluginUpdate is an update that update_plugin may install.
type pluginUpdate struct {
	slug, from, to string
	// path is the site's WordPress directory, from the configuration.
	path string
	// active is true for an active plugin, which WordPress puts behind its
	// maintenance page while it updates.
	active bool
	// unsure names the WP-CLI, such as "WP-CLI 2.10.0", when it is too old
	// to tell a blocked update from an installable one.
	unsure string
}

func (*updatePlugin) Name() string { return "update_plugin" }

func (*updatePlugin) Description() string {
	return "Update one installed plugin to the version that its update offers, as WordPress's own updater does. " +
		"This tool changes the site: call it only when the user asked for the update. " +
		"Depending on how the user started the run, each call waits for their approval or runs without asking. " +
		"No backup is made. Only a plugin that list_plugins shows with an update available can be updated, never one whose update is blocked. " +
		"The updates are read again before the user is asked, and the call runs nothing if the versions changed after they were shown for approval. " +
		"The result gives the installed version, the home page's status, and the command that installs the previous version again."
}

func (*updatePlugin) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "plugin": {
      "type": "string",
      "description": "The plugin's name as list_plugins shows it, such as \"akismet\"."
    }
  },
  "required": ["plugin"],
  "additionalProperties": false
}`)
}

func (*updatePlugin) Permission() domain.Permission { return domain.PermissionMutating }

// Describe says what the call would install, from the updates read again just
// now, for the user to confirm. A plugin it can't update is an invalid_params
// error, and nothing runs.
func (t *updatePlugin) Describe(ctx context.Context, raw json.RawMessage) (string, error) {
	slug, err := pluginParam(raw)
	if err != nil {
		return "", err
	}
	u, err := t.find(ctx, slug)
	if err != nil {
		return "", err
	}
	t.shown[slug] = u
	return u.describe(), nil
}

// describe is what the question shows about the update. Every value in it is
// capped, so it fits domain.MaxActionText, which the question and the report
// show whole.
func (u pluginUpdate) describe() string {
	lines := []string{
		fmt.Sprintf("Update the plugin %s from %s to %s.", u.slug, u.from, u.to),
		"No backup is made. " + u.restore(),
	}
	if u.unsure != "" {
		lines = append(lines, u.unsure+" can't tell whether an update can be installed on this site, so this one may not be installable.")
	}
	if u.active {
		lines = append(lines, "The plugin is active, so the site shows WordPress's maintenance page while it updates.")
	}
	return strings.Join(lines, "\n")
}

// Execute installs the update that Describe showed, if the site still offers
// it. Once it starts, the update runs to its end, or to its own timeout,
// whatever happens to the run: a plugin cut off halfway can be missing, and an
// active one leaves the site on its maintenance page. Then it reads the
// installed version and requests the home page.
func (t *updatePlugin) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	if ctx.Err() != nil {
		return agent.Result{}, notUpdated("the run had ended.")
	}
	slug, err := pluginParam(raw)
	if err != nil {
		return agent.Result{}, err
	}
	// One approval is for one update.
	shown, ok := t.shown[slug]
	delete(t.shown, slug)
	u, err := t.find(ctx, slug)
	switch {
	case err != nil:
		return agent.Result{}, notReadAgain(ctx, err)
	case !ok:
		return agent.Result{}, notUpdated("it was never shown for approval.")
	case u.from != shown.from || u.to != shown.to:
		// In auto, nobody confirmed: the versions were shown for approval.
		return agent.Result{}, notUpdated(fmt.Sprintf("the versions changed after they were shown for approval (%s %s → %s, now %s → %s). "+
			"If the user still wants it, call update_plugin again: the new versions are shown first.",
			slug, shown.from, shown.to, u.from, u.to))
	}
	before := t.home(ctx)
	wp, err := t.set.wp(ctx)
	if err != nil {
		return agent.Result{}, notReadAgain(ctx, err)
	}
	if ctx.Err() != nil {
		return agent.Result{}, notUpdated("the run had ended.")
	}

	// Detached from the run, and its program from the terminal's Ctrl-C: they
	// would cut the update off. The checks afterwards are detached too.
	updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), updateTimeout+updateMargin)
	defer cancel()
	_, updateErr := t.set.run(updateCtx, Command{Argv: wp.Args(true, "plugin", "update", slug), Timeout: updateTimeout, Detached: true})

	checkCtx, cancelCheck := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancelCheck()
	installed, versionErr := t.installed(checkCtx, wp, slug)
	after := t.home(checkCtx)
	interrupted := ctx.Err() != nil

	if updateErr != nil {
		return agent.Result{}, u.failed(updateErr, installed, versionErr, before, after)
	}
	if before.ok() && !after.ok() {
		return agent.Result{}, &domain.ToolError{
			Kind: domain.KindFailed,
			Message: fmt.Sprintf("%s was updated from %s to %s, but the home page no longer answers 200: %s. No backup was made. %s %s",
				slug, u.from, u.to, after.answer(), u.restore(), installedLine(installed, versionErr)),
		}
	}

	var b strings.Builder
	warn := !after.ok()
	switch {
	case versionErr != nil:
		warn = true
		fmt.Fprintf(&b, "WP-CLI ran the update of %s from %s to %s, but the installed version could not be read: %s.\n",
			slug, u.from, u.to, format.Clause(versionErr.Error()))
	case installed != u.to:
		warn = true
		fmt.Fprintf(&b, "WP-CLI ran the update of %s, but the installed version is %s, not %s, the version that was confirmed.\n",
			slug, installed, u.to)
	default:
		fmt.Fprintf(&b, "Updated %s from %s to %s.\n", slug, u.from, u.to)
		b.WriteString(installedLine(installed, nil) + "\n")
	}
	b.WriteString(homeLine(before, after) + "\n")
	if interrupted {
		b.WriteString("The run was interrupted while the update or the checks after it ran, and they were left to finish.\n")
	}
	b.WriteString("No backup was made. " + u.restore() + "\n")
	return agent.Result{Content: b.String(), Summary: u.summary(installed, versionErr, after), Warn: warn}, nil
}

// pluginParam decodes and checks the parameters: one plugin name, which must
// look like one before it goes near a command.
func pluginParam(raw json.RawMessage) (string, error) {
	p, err := DecodeParams[updatePluginParams](raw)
	if err != nil {
		return "", err
	}
	switch {
	case p.Plugin == "":
		return "", invalidParams(`parameter "plugin" is required: the plugin's name as list_plugins shows it`)
	case utf8.RuneCountInString(p.Plugin) > maxSlug:
		return "", invalidParams("the plugin's name is longer than %d characters", maxSlug)
	case !slugPattern.MatchString(p.Plugin):
		return "", invalidParams("%q is not a plugin name: give the name as list_plugins shows it, such as \"akismet\"", p.Plugin)
	case sanitize.Text(p.Plugin) != p.Plugin:
		// The question would show "[redacted]" instead of the plugin.
		return "", invalidParams("the plugin's name looks like a secret, which wp-agent masks, so the question couldn't show it: " +
			"give the name as list_plugins shows it")
	}
	return p.Plugin, nil
}

// find reads the plugin list again, with the site's code loaded as
// list_plugins reads it, and returns the plugin's installable update. A plugin
// that isn't installed, has no update or has a blocked one is an
// invalid_params error.
func (t *updatePlugin) find(ctx context.Context, slug string) (pluginUpdate, error) {
	if t.set.env.StrictReadOnly {
		return pluginUpdate{}, &domain.ToolError{
			Kind:    domain.KindDenied,
			Message: "--strict-read-only promises that nothing is written, so update_plugin changes nothing.",
		}
	}
	l, err := t.set.readExtensions(ctx, "plugin")
	if err != nil {
		return pluginUpdate{}, withStep("read the plugin list", err)
	}
	if l.crash != "" {
		// The list was read without the site's code, which an update with it
		// would crash on, and without it may not see the same update.
		return pluginUpdate{}, &domain.ToolError{
			Kind: domain.KindFailed,
			Message: fmt.Sprintf("The site's code crashes when WordPress loads (%s), so wp-agent updates no plugin on it. "+
				"Fix the crash first, or update the plugin by hand.", l.crash),
		}
	}
	i := -1
	for j, e := range l.items {
		if e.Name == slug {
			i = j
			break
		}
	}
	if i < 0 {
		return pluginUpdate{}, invalidParams("%s is not an installed plugin. list_plugins gives their names", slug)
	}
	e := l.items[i]
	switch e.Status {
	case "active", "inactive", "active-network":
	case "must-use":
		return pluginUpdate{}, invalidParams("%s is a must-use plugin (status %q): %s", slug, e.Status, regularOnly)
	case "dropin":
		return pluginUpdate{}, invalidParams("%s is a drop-in (status %q): %s", slug, e.Status, regularOnly)
	default:
		return pluginUpdate{}, invalidParams("%s has the status %q: %s", slug, e.Status, regularOnly)
	}
	switch {
	case e.block != nil:
		why := needs(*e.block, e.met)
		if e.block.NoPackage {
			why += ", and no update file is provided"
		}
		return pluginUpdate{}, invalidParams("the update of %s to %s is blocked: it %s, so it can't be installed on this site", slug, e.newVersion, why)
	case !e.hasUpdate:
		return pluginUpdate{}, invalidParams("%s has no update to install", strings.TrimSpace(slug+" "+e.Version))
	case !plainVersion(e.Version) || !plainVersion(e.newVersion):
		return pluginUpdate{}, invalidParams("WP-CLI lists %s at version %q with an update to %q: "+
			"wp-agent updates a plugin only when both versions are plain version numbers, such as 5.0 and 5.7.2, "+
			"so that the command to go back is safe to run", slug, e.Version, e.newVersion)
	}
	u := pluginUpdate{slug: slug, from: e.Version, to: e.newVersion, path: t.set.env.WP.Path, active: e.Status == "active" || e.Status == "active-network"}
	if l.old {
		info, err := t.set.cliInfo(ctx)
		if err != nil {
			return pluginUpdate{}, withStep("read the WP-CLI information", err)
		}
		// The version is site output: it is named only when it is plain.
		u.unsure = "This WP-CLI"
		if plainVersion(info.WPCLIVersion) {
			u.unsure = "WP-CLI " + info.WPCLIVersion
		}
	}
	return u, nil
}

// regularOnly ends the refusal of a plugin that WordPress doesn't update.
const regularOnly = "update_plugin updates only active and inactive plugins"

// plainVersion reports whether v is a version number such as 5.7.2 or
// 2.0.0-beta1, short enough to show.
func plainVersion(v string) bool {
	got, err := wpcli.ParseVersion(v)
	return err == nil && got == v && len(v) <= maxVersion
}

// installed reads the version of the plugin that is installed now. Its
// program runs out of the terminal's Ctrl-C, like the update's: the check is
// read-only and bounded by ctx, and a Ctrl-C would leave the result without
// the version.
func (t *updatePlugin) installed(ctx context.Context, wp wpcli.Builder, slug string) (string, error) {
	out, err := t.set.run(ctx, Command{Argv: wp.Args(false, "plugin", "get", slug), Detached: true})
	if err != nil {
		return "", err
	}
	p, err := wpcli.Decode[struct {
		Version looseString `json:"version"`
	}](out.Stdout)
	if err != nil {
		return "", err
	}
	if p.Version == "" {
		return "", errors.New("WP-CLI gave no version")
	}
	return string(p.Version), nil
}

// homeCheck is what the home page answered.
type homeCheck struct {
	status int
	// text is the answer as the result shows it: "200", or why there was none.
	text string
}

func (h homeCheck) ok() bool { return h.status == http.StatusOK }

// answer is "it answered 500", or "no answer: ...".
func (h homeCheck) answer() string {
	if h.status == 0 {
		return h.text
	}
	return "it answered " + h.text
}

// home requests the home page, at the site's configured address.
func (t *updatePlugin) home(ctx context.Context) homeCheck {
	res, err := t.set.env.Prober.Get(ctx, "/")
	switch {
	case err != nil:
		return homeCheck{text: "no answer: " + format.Clause(err.Error())}
	case res.RefusedRedirect != "":
		return homeCheck{status: res.Status, text: fmt.Sprintf("%d, a redirect to %s that wasn't followed: %s", res.Status, res.RefusedRedirect, res.RefusedReason)}
	}
	return homeCheck{status: res.Status, text: strconv.Itoa(res.Status)}
}

// homeLine says what the home page answered after the update, and before it.
func homeLine(before, after homeCheck) string {
	if before.text == after.text {
		return "Home page: " + after.text + ", as before the update."
	}
	return "Home page: " + after.text + "; it was " + before.text + " before the update."
}

func installedLine(installed string, err error) string {
	if err != nil {
		return "The installed version could not be read: " + format.Clause(err.Error()) + "."
	}
	return "Installed version now: " + installed + "."
}

// restore is the command that installs the version from before the update
// again, with where to run it and its caveat. WP-CLI downloads that version
// from WordPress.org, whatever plugin has the name there: for a commercial
// plugin, that can be another plugin. The site's path is shown only when it
// is plain, so the line is safe to paste.
func (u pluginUpdate) restore() string {
	where := "--path set to it"
	if len(u.path) <= maxShownPath && plainPath.MatchString(u.path) {
		where = "--path=" + u.path
	}
	return fmt.Sprintf("To go back, run this on the server, in the site's directory or with %s: wp plugin install %s --version=%s --force. "+
		"For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name.",
		where, u.slug, u.from)
}

// summary is "akismet 5.0 → 5.7.2; home page 200".
func (u pluginUpdate) summary(installed string, versionErr error, after homeCheck) string {
	now := installed
	switch {
	case versionErr != nil:
		now = "version unknown"
	case installed != u.to:
		now += ", not " + u.to
	}
	home := "home page " + after.text
	if after.status == 0 {
		home = "home page gave no answer"
	}
	return fmt.Sprintf("%s %s → %s; %s", u.slug, u.from, now, home)
}

// failed is the error of an update that failed: the restore command, the
// installed version and the home page come before the cause, so that a
// record that cuts the message keeps them. It doesn't wrap the cause, so the
// message is never replaced by one about the run's end.
//
// A lost connection keeps its kind, which ends the run. Its outcome is
// unknown, not a failure: the update may have finished on the server, so the
// message says to check the installed version before going back.
func (u pluginUpdate) failed(cause error, installed string, versionErr error, before, after homeCheck) error {
	rest := fmt.Sprintf("%s %s The cause: %s.", installedLine(installed, versionErr), homeLine(before, after), format.Clause(cause.Error()))
	if domain.KindOf(cause) == domain.KindConnectionLost {
		return &domain.ToolError{
			Kind: domain.KindConnectionLost,
			Message: fmt.Sprintf("The outcome of the update of %s from %s to %s is unknown: the connection to the site was lost while it ran, "+
				"and the update may have finished on the server. Check the installed version first, with wp plugin get %s --field=version, "+
				"before you go back. No backup was made. %s %s",
				u.slug, u.from, u.to, u.slug, u.restore(), rest),
		}
	}
	return &domain.ToolError{
		Kind: domain.KindFailed,
		Message: fmt.Sprintf("The update of %s from %s to %s failed, and no backup was made. %s %s",
			u.slug, u.from, u.to, u.restore(), rest),
	}
}

// notUpdated is the error of a call that ran nothing. The loop reports it as
// denied, with this message as the reason.
func notUpdated(why string) *domain.ToolError {
	return &domain.ToolError{Kind: domain.KindDenied, Message: "The update did not run: " + why, NothingRan: true}
}

// notReadAgain is the error of Execute when what it reads again before the
// update fails: invalid parameters stay so, for the model to correct, and
// anything else ran nothing, so it is denied. A lost connection keeps its
// kind, which ends the run.
func notReadAgain(ctx context.Context, err error) error {
	switch {
	case domain.KindOf(err) == domain.KindInvalidParams:
		return err
	case ctx.Err() != nil:
		return notUpdated("the run had ended.")
	}
	e := notUpdated("the plugin list couldn't be read again: " + format.Clause(err.Error()) + ".")
	if domain.KindOf(err) == domain.KindConnectionLost {
		e.Kind = domain.KindConnectionLost
	}
	return e
}
