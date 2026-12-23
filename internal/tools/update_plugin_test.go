package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

var (
	// The commands of update_plugin for akismet, the demo's old plugin. The
	// update loads the site's code, as the plugin list does, so it installs
	// the update the list offered, a commercial plugin's included.
	updateArgv    = acmeCLI.Args(true, "plugin", "update", "akismet")
	pluginGetArgv = acmeCLI.Args(false, "plugin", "get", "akismet")
)

const (
	akismet = `{"plugin":"akismet"}`
	// akismetRestore is the command that installs the version before the
	// update again, with where to run it and its caveat.
	akismetRestore = "To go back, run this on the server, in the site's directory or with --path=/srv/acme: " +
		"wp plugin install akismet --version=5.0 --force. " +
		"For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name."
)

// updateRunner answers update_plugin with the output captured from the demo
// with a WP-CLI version: its plugin list, then, with WP-CLI 3.0, the update of
// akismet and what "plugin get" read afterwards.
func updateRunner(t *testing.T, v string) *fakeRunner {
	t.Helper()
	return pluginRunner(t, v).
		Answer(updateArgv, Output{Stdout: fixture(t, "3.0", "plugin_update.json")}).
		Answer(pluginGetArgv, Output{Stdout: fixture(t, "3.0", "plugin_get.json")})
}

// homeAnswers is a prober whose home page answers each status in turn: before
// the update, then after it.
func homeAnswers(t *testing.T, statuses ...int) *fakeProber {
	t.Helper()
	p := newFakeProber(t)
	for _, s := range statuses {
		p.Then("/", Response{URL: "https://example.com/", Status: s, Header: http.Header{}}, nil)
	}
	return p
}

func updateSet(r Runner, p Prober) *Set { return New(Env{Runner: r, Prober: p, WP: acme}) }

// ran reports whether a command of r started with the WP-CLI subcommand sub,
// such as "plugin update".
func ran(r *fakeRunner, sub string) bool {
	return slices.ContainsFunc(r.Calls, func(c Command) bool { return strings.HasPrefix(subcommand(c.Argv), sub) })
}

func TestUpdatePlugin(t *testing.T) {
	r := updateRunner(t, "3.0")
	p := homeAnswers(t, 200, 200)
	tool := updateSet(r, p).updatePlugin()

	text, err := tool.Describe(context.Background(), []byte(akismet))
	require.NoError(t, err)
	assert.Equal(t, "Update the plugin akismet from 5.0 to 5.7.2.\nNo backup is made. "+akismetRestore, text)

	res, err := tool.Execute(context.Background(), []byte(akismet))

	require.NoError(t, err)
	assert.Equal(t, "Updated akismet from 5.0 to 5.7.2.\n"+
		"Installed version now: 5.7.2.\n"+
		"Home page: 200, as before the update.\n"+
		"No backup was made. "+akismetRestore+"\n", res.Content)
	assert.Equal(t, "akismet 5.0 → 5.7.2; home page 200", res.Summary)
	assert.False(t, res.Warn)
	assert.Empty(t, res.Facts, "an update gathers no facts")
	assert.Equal(t, [][]string{cliInfoArgv, pluginListArgv, coreVersionArgv, pluginListArgv, updateArgv, pluginGetArgv}, argvs(r),
		"the updates are read again before the prompt and before the update, which is checked afterwards")
	assert.Equal(t, []string{"/", "/"}, p.Calls, "the home page before and after the update")
	update := r.Calls[4]
	assert.Equal(t, 5*time.Minute, update.Timeout, "the update has 5 minutes of its own")
	for i, c := range r.Calls {
		assert.Equal(t, i >= 4, c.Detached, "only the update and the check after it run out of the terminal's Ctrl-C: %q", c.Argv)
	}
	assert.False(t, slices.ContainsFunc(update.Argv, func(a string) bool { return strings.HasPrefix(a, "--version") }),
		"--version works only for plugins from WordPress.org")
}

func TestUpdatePluginReadsTheUpdatesForEachPrompt(t *testing.T) {
	r := updateRunner(t, "3.0")
	tool := updateSet(r, nil).updatePlugin()

	for range 2 {
		_, err := tool.Describe(context.Background(), []byte(akismet))
		require.NoError(t, err)
	}

	assert.Equal(t, 2, r.Count(pluginListArgv), "never from a list read earlier in the run")
	assert.False(t, ran(r, "plugin update"))
}

// TestUpdatePluginRefusesWhatItCantUpdate: a plugin that isn't installed, has
// no update or an update that is blocked is invalid_params, which the model
// can correct, and nothing runs, in Describe as in Execute.
func TestUpdatePluginRefusesWhatItCantUpdate(t *testing.T) {
	tests := []struct {
		name, version, params, want string
		// listed is true when the plugin list is read before the refusal.
		listed bool
	}{
		{"not installed", "3.0", `{"plugin":"acme-shop"}`, `acme-shop is not an installed plugin. list_plugins gives their names`, true},
		{"another case", "3.0", `{"plugin":"Akismet"}`, `Akismet is not an installed plugin`, true},
		{"no update", "3.0", `{"plugin":"hello"}`, `hello 1.7.2 has no update to install`, true},
		{"up to date", "3.0", `{"plugin":"acme-gallery"}`, `acme-gallery 3.1.2 has no update to install`, true},
		{"a drop-in", "3.0", `{"plugin":"advanced-cache.php"}`, `advanced-cache.php is a drop-in (status "dropin")`, true},
		{"blocked", "3.0", `{"plugin":"acme-forms"}`, `the update of acme-forms to 2.0.0 is blocked: it needs PHP 8.4, so it can't be installed on this site`, true},
		{"blocked, WP-CLI 2.12", "2.12", `{"plugin":"acme-forms"}`, `the update of acme-forms to 2.0.0 is blocked: it needs PHP 8.4`, true},
		{"no plugin", "3.0", `{}`, `parameter "plugin" is required`, false},
		{"empty", "3.0", `{"plugin":""}`, `parameter "plugin" is required`, false},
		{"an option", "3.0", `{"plugin":"--version=1.0"}`, `"--version=1.0" is not a plugin name`, false},
		{"a path", "3.0", `{"plugin":"../akismet"}`, `"../akismet" is not a plugin name`, false},
		{"a space", "3.0", `{"plugin":"akismet extra"}`, `is not a plugin name`, false},
		{"a line break", "3.0", `{"plugin":"akismet\n"}`, `is not a plugin name`, false},
		{"too long", "3.0", `{"plugin":"` + strings.Repeat("a", 81) + `"}`, `is longer than 80 characters`, false},
		{"another parameter", "3.0", `{"plugin":"akismet","version":"5.1"}`, `unknown parameter "version"`, false},
		// The prompt must show the plugin as it is, never "[redacted]".
		{
			"a name the report masks", "3.0", `{"plugin":"ghp_abcdefghijklmnopqrstuvwxyz0123456789"}`,
			`the plugin's name looks like a secret, which wp-agent masks, so the question couldn't show it`, false,
		},
		{"not a string", "3.0", `{"plugin":["akismet"]}`, `parameter "plugin" must be of type string`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, step := range []string{"Describe", "Execute"} {
				r := updateRunner(t, tt.version)
				tool := updateSet(r, homeAnswers(t)).updatePlugin()

				var err error
				if step == "Describe" {
					_, err = tool.Describe(context.Background(), []byte(tt.params))
				} else {
					_, err = tool.Execute(context.Background(), []byte(tt.params))
				}

				require.Error(t, err, step)
				assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err), step)
				assert.Contains(t, err.Error(), tt.want, step)
				assert.False(t, ran(r, "plugin update") || ran(r, "plugin get"), "%s: nothing changes", step)
				assert.Equal(t, tt.listed, ran(r, "plugin list"), "%s: the list is read only for a valid name", step)
			}
		})
	}
}

// TestUpdatePluginFromAnOldWPCLI: WP-CLI before 2.12 can't tell a blocked
// update from an installable one, so the prompt says the update may not
// install.
func TestUpdatePluginFromAnOldWPCLI(t *testing.T) {
	r := updateRunner(t, "2.10")
	tool := updateSet(r, homeAnswers(t, 200, 200)).updatePlugin()

	text, err := tool.Describe(context.Background(), []byte(akismet))

	require.NoError(t, err)
	assert.Equal(t, "Update the plugin akismet from 5.0 to 5.7.2.\nNo backup is made. "+akismetRestore+"\n"+
		"WP-CLI 2.10.0 can't tell whether an update can be installed on this site, so this one may not be installable.", text)
	_, err = tool.Execute(context.Background(), []byte(akismet))
	require.NoError(t, err)
	assert.Equal(t, 1, r.Count(updateArgv))
}

// TestUpdatePluginNamesOnlyAPlainWPCLIVersion: the version that WP-CLI gives
// is site output. The question names it only when it is a plain version
// number, short enough to show.
func TestUpdatePluginNamesOnlyAPlainWPCLIVersion(t *testing.T) {
	info := strings.Replace(fixture(t, "2.10", "cli_info.json"), `"wp_cli_version":"2.10.0"`,
		`"wp_cli_version":"2.10.0-alpha-`+strings.Repeat("x", 40)+`"`, 1)
	r := updateRunner(t, "2.10").Answer(cliInfoArgv, Output{Stdout: info})
	tool := updateSet(r, nil).updatePlugin()

	text, err := tool.Describe(context.Background(), []byte(akismet))

	require.NoError(t, err)
	assert.Contains(t, text, "\nThis WP-CLI can't tell whether an update can be installed on this site")
	assert.NotContains(t, text, "xxx")
}

// TestUpdatePluginTextsFitTheirCaps: the question shows the whole
// description, and the report keeps it, at the longest that the tool allows:
// the longest name and versions, a WP-CLI version, an active plugin and the
// longest path shown. A failed update's reason, which the report caps the same
// way, keeps the command to go back and its caveat.
func TestUpdatePluginTextsFitTheirCaps(t *testing.T) {
	version := "10.20.30-beta.123456"
	require.True(t, plainVersion(version))
	require.Len(t, version, maxVersion)
	u := pluginUpdate{
		slug: strings.Repeat("a", maxSlug), from: version, to: version,
		path: "/" + strings.Repeat("p", maxShownPath-1), active: true, unsure: "WP-CLI " + version,
	}
	require.True(t, slugPattern.MatchString(u.slug))
	require.Contains(t, u.restore(), "--path="+u.path, "the longest path that is shown")
	failed := []string{
		u.failed(errors.New("the cause"), version, nil, homeCheck{status: 200, text: "200"}, homeCheck{text: "no answer: " + strings.Repeat("x", 300)}).Error(),
		u.failed(&domain.ToolError{Kind: domain.KindConnectionLost, Message: "the cause"}, "", errors.New("the connection was lost"),
			homeCheck{status: 200, text: "200"}, homeCheck{status: 200, text: "200"}).Error(),
	}

	description := u.describe()

	t.Logf("%d characters: %s", utf8.RuneCountInString(description), description)
	assert.LessOrEqual(t, utf8.RuneCountInString(description), domain.MaxActionText)
	for _, f := range failed {
		before, _, ok := strings.Cut(f, u.restore())
		require.True(t, ok, f)
		assert.LessOrEqual(t, utf8.RuneCountInString(before+u.restore()), domain.MaxActionText, f)
	}
}

// TestUpdatePluginSaysWhereToGoBack: the restore command runs on the server,
// in the site's directory or with --path. The path from the configuration is
// shown in it only when it is plain, so the line is safe to paste: a path
// with a space, a character that a shell reads, or one that is long, is named
// instead.
func TestUpdatePluginSaysWhereToGoBack(t *testing.T) {
	const named = "To go back, run this on the server, in the site's directory or with --path set to it: "
	for _, tt := range []struct{ path, want string }{
		{"/srv/acme", "To go back, run this on the server, in the site's directory or with --path=/srv/acme: "},
		{"/home/acme/public_html/wp_1.2-x", "in the site's directory or with --path=/home/acme/public_html/wp_1.2-x: "},
		{"/srv/acme site", named},
		{"/srv/acme;id", named},
		{"/srv/$(id)", named},
		{"/srv/" + strings.Repeat("a", 96), named},
	} {
		t.Run(tt.path, func(t *testing.T) {
			text := pluginUpdate{slug: "akismet", from: "5.0", to: "5.7.2", path: tt.path}.restore()

			assert.Contains(t, text, tt.want+"wp plugin install akismet --version=5.0 --force. ")
			assert.True(t, strings.HasSuffix(text, ". For a plugin that doesn't come from WordPress.org, don't run it: "+
				"it can install a different plugin that WordPress.org has under the same name."), text)
		})
	}
}

// TestUpdatePluginOfAnActivePlugin: WordPress shows its maintenance page while
// an active plugin updates, and the prompt says so.
func TestUpdatePluginOfAnActivePlugin(t *testing.T) {
	list := `[{"name":"acme-gallery","status":"active","update":"available","version":"3.1.2","update_version":"3.2.0",` +
		`"requires":"6.0","requires_php":"7.4","update_unavailable_reason":""}]`
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list})
	tool := updateSet(r, nil).updatePlugin()

	text, err := tool.Describe(context.Background(), []byte(`{"plugin":"acme-gallery"}`))

	require.NoError(t, err)
	assert.Equal(t, "Update the plugin acme-gallery from 3.1.2 to 3.2.0.\n"+
		"No backup is made. To go back, run this on the server, in the site's directory or with --path=/srv/acme: "+
		"wp plugin install acme-gallery --version=3.1.2 --force. "+
		"For a plugin that doesn't come from WordPress.org, don't run it: it can install a different plugin that WordPress.org has under the same name.\n"+
		"The plugin is active, so the site shows WordPress's maintenance page while it updates.", text)
}

// TestUpdatePluginUpdatesOnlyRegularPlugins: WordPress doesn't update
// must-use plugins and drop-ins, so a row of one is refused even when it claims
// an update. A plugin active on a whole network is updated.
func TestUpdatePluginUpdatesOnlyRegularPlugins(t *testing.T) {
	for _, tt := range []struct{ status, want string }{
		{"must-use", `acme-loader is a must-use plugin (status "must-use"): update_plugin updates only active and inactive plugins`},
		{"dropin", `acme-loader is a drop-in (status "dropin"): update_plugin updates only active and inactive plugins`},
		{"broken", `acme-loader has the status "broken": update_plugin updates only active and inactive plugins`},
		{"active-network", ""},
	} {
		t.Run(tt.status, func(t *testing.T) {
			list := `[{"name":"acme-loader","status":"` + tt.status + `","update":"available","version":"1.0","update_version":"1.1"}]`
			r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list})
			tool := updateSet(r, nil).updatePlugin()

			_, err := tool.Describe(context.Background(), []byte(`{"plugin":"acme-loader"}`))

			if tt.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

// TestUpdatePluginNeedsPlainVersions: the versions come from the site, and the
// old one goes into the command the user may paste to go back, so both must be
// plain version numbers.
func TestUpdatePluginNeedsPlainVersions(t *testing.T) {
	for _, tt := range []struct{ name, version, update string }{
		{"a command in the version", "5.0; rm -rf ~", "5.7.2"},
		{"a command in the update", "5.0", "5.7.2 $(id)"},
		{"no version", "", "5.7.2"},
		{"no update version", "5.0", ""},
		{"a long version", "5.0." + strings.Repeat("1.", 10) + "1", "5.7.2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row, err := json.Marshal(map[string]string{
				"name": "akismet", "status": "inactive", "update": "available", "version": tt.version, "update_version": tt.update,
			})
			require.NoError(t, err)
			r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: "[" + string(row) + "]"})
			tool := updateSet(r, nil).updatePlugin()

			_, err = tool.Describe(context.Background(), []byte(akismet))

			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Contains(t, err.Error(), "wp-agent updates a plugin only when both versions are plain version numbers")
		})
	}
}

// TestUpdatePluginRefusesAChangedUpdate: Execute reads the updates again, and
// runs nothing when the versions differ from those that the user confirmed.
func TestUpdatePluginRefusesAChangedUpdate(t *testing.T) {
	row := func(version, update string) string {
		return `[{"name":"akismet","status":"inactive","update":"available","version":"` + version +
			`","update_version":"` + update + `","requires":"5.8","requires_php":"7.2","update_unavailable_reason":""}]`
	}
	for _, tt := range []struct{ name, now, want string }{
		{
			"a newer update", row("5.0", "5.7.3"),
			"The update did not run: the versions changed after they were shown for approval (akismet 5.0 → 5.7.2, now 5.0 → 5.7.3). " +
				"If the user still wants it, call update_plugin again: the new versions are shown first.",
		},
		{
			"another installed version", row("5.1", "5.7.2"),
			"the versions changed after they were shown for approval (akismet 5.0 → 5.7.2, now 5.1 → 5.7.2).",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: row("5.0", "5.7.2")})
			tool := updateSet(r, homeAnswers(t)).updatePlugin()
			_, err := tool.Describe(context.Background(), []byte(akismet))
			require.NoError(t, err)
			r.Answer(pluginListArgv, Output{Stdout: tt.now})

			_, err = tool.Execute(context.Background(), []byte(akismet))

			require.Error(t, err)
			assert.Equal(t, domain.KindDenied, domain.KindOf(err), "nothing ran")
			assert.Contains(t, err.Error(), tt.want)
			assert.False(t, ran(r, "plugin update"))
		})
	}
	t.Run("no update any more", func(t *testing.T) {
		r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: row("5.0", "5.7.2")})
		tool := updateSet(r, homeAnswers(t)).updatePlugin()
		_, err := tool.Describe(context.Background(), []byte(akismet))
		require.NoError(t, err)
		r.Answer(pluginListArgv, Output{Stdout: `[{"name":"akismet","status":"inactive","update":"none","version":"5.7.2","update_version":""}]`})

		_, err = tool.Execute(context.Background(), []byte(akismet))

		require.Error(t, err)
		assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
		assert.Contains(t, err.Error(), "akismet 5.7.2 has no update to install")
		assert.False(t, ran(r, "plugin update"))
	})
}

// TestUpdatePluginRunsOnlyWhatWasDescribed: Execute runs only an update that
// Describe showed for approval, once.
func TestUpdatePluginRunsOnlyWhatWasDescribed(t *testing.T) {
	t.Run("never described", func(t *testing.T) {
		r := updateRunner(t, "3.0")
		tool := updateSet(r, homeAnswers(t)).updatePlugin()

		_, err := tool.Execute(context.Background(), []byte(akismet))

		require.Error(t, err)
		assert.Equal(t, domain.KindDenied, domain.KindOf(err))
		assert.Contains(t, err.Error(), "The update did not run: it was never shown for approval.")
		assert.False(t, ran(r, "plugin update"))
	})
	t.Run("run twice", func(t *testing.T) {
		r := updateRunner(t, "3.0")
		tool := updateSet(r, homeAnswers(t, 200, 200)).updatePlugin()
		_, err := tool.Describe(context.Background(), []byte(akismet))
		require.NoError(t, err)
		_, err = tool.Execute(context.Background(), []byte(akismet))
		require.NoError(t, err)

		_, err = tool.Execute(context.Background(), []byte(akismet))

		require.Error(t, err)
		assert.Equal(t, domain.KindDenied, domain.KindOf(err))
		assert.Equal(t, 1, r.Count(updateArgv), "one approval, one update")
	})
}

// TestUpdatePluginOnceTheRunHasEnded: after Ctrl-C or the timeout, nothing
// runs, not even the list.
func TestUpdatePluginOnceTheRunHasEnded(t *testing.T) {
	r := updateRunner(t, "3.0")
	tool := updateSet(r, homeAnswers(t)).updatePlugin()
	_, err := tool.Describe(context.Background(), []byte(akismet))
	require.NoError(t, err)
	before := len(r.Calls)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = tool.Execute(ctx, []byte(akismet))

	require.Error(t, err)
	assert.Equal(t, domain.KindDenied, domain.KindOf(err))
	assert.Contains(t, err.Error(), "The update did not run: the run had ended.")
	assert.Len(t, r.Calls, before, "nothing ran")
}

// TestUpdatePluginFailsBeforeTheUpdateAsNotRun: when Execute can't read the
// plugin list again, nothing ran, so the call is denied, with the reason. A
// lost connection keeps its kind, which ends the run, and says that nothing
// ran.
func TestUpdatePluginFailsBeforeTheUpdateAsNotRun(t *testing.T) {
	lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "The SSH connection to example-host was lost."}
	tests := []struct {
		name string
		// second answers the plugin list that Execute reads. It may end the run.
		second   func(cancel context.CancelFunc) (Output, error)
		wantKind domain.ErrorKind
		want     string
	}{
		{
			name:     "the list fails",
			second:   func(context.CancelFunc) (Output, error) { return Output{ExitCode: 1, Stderr: "Error: nope"}, nil },
			wantKind: domain.KindDenied,
			want:     "The update did not run: the plugin list couldn't be read again: read the plugin list: wp exited with code 1: Error: nope.",
		},
		{
			name: "Ctrl-C during the list",
			second: func(cancel context.CancelFunc) (Output, error) {
				cancel()
				return Output{}, context.Canceled
			},
			wantKind: domain.KindDenied,
			want:     "The update did not run: the run had ended.",
		},
		{
			name:     "the connection is lost",
			second:   func(context.CancelFunc) (Output, error) { return Output{}, lost },
			wantKind: domain.KindConnectionLost,
			want:     "The update did not run: the plugin list couldn't be read again: read the plugin list: The SSH connection to example-host was lost.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			lists := 0
			inner := updateRunner(t, "3.0")
			r := &answerRunner{fakeRunner: inner, answer: func(c Command) *fakeAnswer {
				if !strings.HasPrefix(subcommand(c.Argv), "plugin list") {
					return nil
				}
				if lists++; lists < 2 {
					return nil
				}
				out, err := tt.second(cancel)
				return &fakeAnswer{out: out, err: err}
			}}
			tool := updateSet(r, homeAnswers(t, 200)).updatePlugin()
			_, err := tool.Describe(ctx, []byte(akismet))
			require.NoError(t, err)

			_, err = tool.Execute(ctx, []byte(akismet))

			require.Error(t, err)
			assert.Equal(t, tt.wantKind, domain.KindOf(err))
			assert.Equal(t, tt.want, err.Error())
			var te *domain.ToolError
			require.True(t, errors.As(err, &te))
			assert.True(t, te.NothingRan, "the record says nothing ran")
			assert.False(t, ran(inner, "plugin update"))
		})
	}
}

// answerRunner is a fakeRunner whose answer can come from a function instead:
// when it returns one, the command is recorded and answered with it.
type answerRunner struct {
	*fakeRunner
	answer func(c Command) *fakeAnswer
}

func (a *answerRunner) Run(ctx context.Context, c Command) (Output, error) {
	if ans := a.answer(c); ans != nil {
		a.Calls = append(a.Calls, c)
		return ans.out, ans.err
	}
	return a.fakeRunner.Run(ctx, c)
}

// hookRunner is a fakeRunner that calls hook before each command.
type hookRunner struct {
	*fakeRunner
	hook func(ctx context.Context, c Command)
}

func (h *hookRunner) Run(ctx context.Context, c Command) (Output, error) {
	h.hook(ctx, c)
	return h.fakeRunner.Run(ctx, c)
}

// TestUpdatePluginIsNotCutHalfway: once it starts, the update runs to its end
// or its own timeout, whatever happens to the run: the run's context ends
// while it runs, and the update's context is still live, with its own
// deadline, past the run's.
func TestUpdatePluginIsNotCutHalfway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var during struct {
		err      error
		deadline time.Time
	}
	r := &hookRunner{fakeRunner: updateRunner(t, "3.0"), hook: func(c context.Context, cmd Command) {
		if strings.HasPrefix(subcommand(cmd.Argv), "plugin update") {
			cancel() // Ctrl-C, while the update runs
			during.err = c.Err()
			during.deadline, _ = c.Deadline()
		}
	}}
	p := homeAnswers(t, 200, 200)
	tool := updateSet(r, p).updatePlugin()
	_, err := tool.Describe(ctx, []byte(akismet))
	require.NoError(t, err)

	res, err := tool.Execute(ctx, []byte(akismet))

	require.NoError(t, err)
	require.Error(t, ctx.Err(), "the run ended during the update")
	require.NoError(t, during.err, "the update's context lived on")
	assert.Greater(t, time.Until(during.deadline), 5*time.Minute, "the update's own deadline, past the run's minute")
	assert.True(t, ran(r.fakeRunner, "plugin get"), "the installed version is still read")
	assert.Equal(t, []string{"/", "/"}, p.Calls, "and the home page is still checked")
	assert.Contains(t, res.Content, "Installed version now: 5.7.2.\n")
	assert.Contains(t, res.Content, "The run was interrupted while the update or the checks after it ran, and they were left to finish.\n")
	assert.Equal(t, "akismet 5.0 → 5.7.2; home page 200", res.Summary)
}

// TestUpdatePluginAfterwards: the result reports the installed version and the
// home page, and gives the restore command. A failed update, or a home page
// that answered 200 and no longer does, is an error that gives it too.
func TestUpdatePluginAfterwards(t *testing.T) {
	gotVersion := func(v string) Output {
		return Output{Stdout: `{"name":"akismet","version":"` + v + `","status":"inactive"}`}
	}
	tests := []struct {
		name    string
		update  Output
		fail    error
		get     *Output
		home    []int
		homeErr error
		// wantErr is the kind of the error, or "" for a result.
		wantErr     domain.ErrorKind
		want        []string
		wantSummary string
		wantWarn    bool
		// notWant is text the error must not have.
		notWant string
	}{
		{
			name: "another version installed", get: new(gotVersion("5.0")), home: []int{200, 200},
			want: []string{
				"WP-CLI ran the update of akismet, but the installed version is 5.0, not 5.7.2, the version that was confirmed.\n",
				"Home page: 200, as before the update.\n", "No backup was made. " + akismetRestore + "\n",
			},
			wantSummary: "akismet 5.0 → 5.0, not 5.7.2; home page 200", wantWarn: true,
		},
		{
			name: "version unreadable", get: &Output{ExitCode: 1, Stderr: "Error: The 'akismet' plugin could not be found."}, home: []int{200, 200},
			want: []string{"WP-CLI ran the update of akismet from 5.0 to 5.7.2, but the installed version could not be read: " +
				"wp exited with code 1: Error: The 'akismet' plugin could not be found.\n", "No backup was made. " + akismetRestore + "\n"},
			wantSummary: "akismet 5.0 → version unknown; home page 200", wantWarn: true,
		},
		{
			name: "home page down before and after", home: []int{503, 503},
			want:        []string{"Updated akismet from 5.0 to 5.7.2.\n", "Home page: 503, as before the update.\n"},
			wantSummary: "akismet 5.0 → 5.7.2; home page 503", wantWarn: true,
		},
		{
			name: "home page up again", home: []int{503, 200},
			want:        []string{"Home page: 200; it was 503 before the update.\n"},
			wantSummary: "akismet 5.0 → 5.7.2; home page 200",
		},
		{
			name: "home page down after", home: []int{200, 500}, wantErr: domain.KindFailed,
			want: []string{"akismet was updated from 5.0 to 5.7.2, but the home page no longer answers 200: it answered 500. " +
				"No backup was made. " + akismetRestore + " Installed version now: 5.7.2."},
		},
		{
			name: "home page gone after", home: []int{200}, homeErr: &domain.ToolError{Kind: domain.KindFailed, Message: "The site refused the connection."},
			wantErr: domain.KindFailed,
			want:    []string{"the home page no longer answers 200: no answer: The site refused the connection. No backup was made. " + akismetRestore},
		},
		{
			name: "update failed", update: errorFixture(t, "3.0", "error_plugin_update.txt"), get: new(gotVersion("5.0")), home: []int{200, 200},
			wantErr: domain.KindFailed,
			want: []string{"The update of akismet from 5.0 to 5.7.2 failed, and no backup was made. " + akismetRestore +
				" Installed version now: 5.0. Home page: 200, as before the update. The cause: wp exited with code 1 and printed no error."},
		},
		{
			name: "update timed out", update: Output{ExitCode: 124}, get: new(gotVersion("5.0")), home: []int{200, 200},
			wantErr: domain.KindFailed,
			want: []string{"The update of akismet from 5.0 to 5.7.2 failed, and no backup was made. " + akismetRestore +
				" Installed version now: 5.0. Home page: 200, as before the update. The cause: The command did not finish within 5m0s and was stopped."},
		},
		{
			// The update may have finished on the host: its outcome is
			// unknown, so the message says to check the version before going
			// back. The kind ends the run.
			name: "connection lost", fail: &domain.ToolError{Kind: domain.KindConnectionLost, Message: "The SSH connection to example-host was lost."},
			get: &Output{}, home: []int{200, 200}, wantErr: domain.KindConnectionLost,
			want: []string{
				"The outcome of the update of akismet from 5.0 to 5.7.2 is unknown: the connection to the site was lost while it ran, " +
					"and the update may have finished on the server. " +
					"Check the installed version first, with wp plugin get akismet --field=version, before you go back. " +
					"No backup was made. " + akismetRestore,
				"The cause: The SSH connection to example-host was lost.",
			},
			notWant: "failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := updateRunner(t, "3.0")
			switch {
			case tt.fail != nil:
				r.Fail(updateArgv, tt.fail)
			case tt.update != (Output{}):
				r.Answer(updateArgv, tt.update)
			}
			if tt.get != nil {
				r.Answer(pluginGetArgv, *tt.get)
				if tt.fail != nil {
					r.Fail(pluginGetArgv, tt.fail)
				}
			}
			p := homeAnswers(t, tt.home...)
			if tt.homeErr != nil {
				p.Then("/", Response{}, tt.homeErr)
			}
			tool := updateSet(r, p).updatePlugin()
			_, err := tool.Describe(context.Background(), []byte(akismet))
			require.NoError(t, err)

			res, err := tool.Execute(context.Background(), []byte(akismet))

			assert.True(t, ran(r, "plugin get"), "the installed version is read in every case")
			assert.Len(t, p.Calls, 2, "the home page is checked before and after, in every case")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, tt.wantErr, domain.KindOf(err))
				for _, w := range tt.want {
					assert.Contains(t, err.Error(), w)
				}
				if tt.notWant != "" {
					assert.NotContains(t, err.Error(), tt.notWant)
				}
				var te *domain.ToolError
				require.True(t, errors.As(err, &te))
				assert.NoError(t, te.Err, "the message says it all, and no context error hides it")
				return
			}
			require.NoError(t, err)
			for _, w := range tt.want {
				assert.Contains(t, res.Content, w)
			}
			assert.Equal(t, tt.wantSummary, res.Summary)
			assert.Equal(t, tt.wantWarn, res.Warn)
		})
	}
}

// TestUpdatePluginUnderStrictReadOnly: --strict-read-only promises no writes.
// The CLI refuses the combination, and the tool refuses to run too.
func TestUpdatePluginUnderStrictReadOnly(t *testing.T) {
	r := updateRunner(t, "3.0")
	tool := New(Env{Runner: r, WP: acme, StrictReadOnly: true}).updatePlugin()

	_, err := tool.Describe(context.Background(), []byte(akismet))

	require.Error(t, err)
	assert.Equal(t, domain.KindDenied, domain.KindOf(err))
	assert.Contains(t, err.Error(), "--strict-read-only")
	assert.Empty(t, r.Calls)
}

// TestUpdatePluginOnASiteWhoseCodeCrashes: the list is then read without the
// site's code, so the update would install something else than the list
// offers, if anything: nothing is offered for approval.
func TestUpdatePluginOnASiteWhoseCodeCrashes(t *testing.T) {
	r := updateRunner(t, "3.0").
		Answer(pluginListArgv, errorFixture(t, "3.0", "error_fatal.txt")).
		Answer(pluginListNoCodeArgv, Output{Stdout: fixture(t, "3.0", "plugin_list.json")})
	tool := updateSet(r, nil).updatePlugin()

	_, err := tool.Describe(context.Background(), []byte(akismet))

	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "The site's code crashes when WordPress loads (")
	assert.Contains(t, err.Error(), "so wp-agent updates no plugin on it. Fix the crash first, or update the plugin by hand.")
	assert.False(t, ran(r, "plugin update"))
}

func TestUpdatePluginTool(t *testing.T) {
	s := testSet(t, newFakeRunner(t))
	var names []string
	for _, tool := range s.Mutating() {
		names = append(names, tool.Name())
	}
	assert.Equal(t, []string{"update_plugin"}, names)

	tool := s.updatePlugin()
	assert.Equal(t, domain.PermissionMutating, tool.Permission())
	assert.Contains(t, tool.Description(), "This tool changes the site: call it only when the user asked for the update. "+
		"Depending on how the user started the run, each call waits for their approval or runs without asking.",
		"true in confirm and in auto, which share the tool's description")
	assert.Contains(t, tool.Description(), "No backup is made")
	var schema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(tool.Schema(), &schema))
	assert.Equal(t, []string{"plugin"}, schema.Required)
	assert.Len(t, schema.Properties, 1)
	assert.Nil(t, Provides("update_plugin", []byte(akismet)), "an update gathers no facts")
}
