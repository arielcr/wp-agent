package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

// pluginColumns are the columns that list_plugins asks WP-CLI 3.x for: those
// it reads, and the reason an update is unavailable.
const pluginColumns = "--fields=name,status,update,version,update_version,requires,requires_php,update_unavailable_reason"

var (
	// The plugin lists of WP-CLI 3.x.
	pluginListArgv       = acmeCLI.Args(true, "plugin", "list", pluginColumns)
	pluginListNoCodeArgv = acmeCLI.Args(false, "plugin", "list", pluginColumns)
	pluginListStrictArgv = acmeCLI.Args(false, "plugin", "list", "--skip-update-check", pluginColumns)
	// The plugin lists before WP-CLI 3.0, which reports the reason wrongly or
	// not at all.
	pluginList2Argv       = acmeCLI.Args(true, "plugin", "list")
	pluginList2NoCodeArgv = acmeCLI.Args(false, "plugin", "list")
	pluginList2StrictArgv = acmeCLI.Args(false, "plugin", "list", "--skip-update-check")

	themeListArgv         = acmeCLI.Args(true, "theme", "list")
	themeListNoCodeArgv   = acmeCLI.Args(false, "theme", "list")
	themeListStrictArgv   = acmeCLI.Args(false, "theme", "list", "--skip-update-check")
	oldWPCLINoticePattern = "WP-CLI 2.10.0 can't detect blocked updates"
)

// pluginLists returns the plugin lists of list_plugins for the fixtures of a
// WP-CLI version: with site code, without it, and under --strict-read-only.
func pluginLists(v string) (withCode, noCode, strict []string) {
	if v == "3.0" {
		return pluginListArgv, pluginListNoCodeArgv, pluginListStrictArgv
	}
	return pluginList2Argv, pluginList2NoCodeArgv, pluginList2StrictArgv
}

// pluginRunner answers list_plugins with the fixtures of a WP-CLI version. The
// WordPress version is there for the requirements of a blocked update.
func pluginRunner(t *testing.T, v string) *fakeRunner {
	t.Helper()
	list, _, _ := pluginLists(v)
	return newFakeRunner(t).
		Answer(cliInfoArgv, Output{Stdout: fixture(t, v, "cli_info.json")}).
		Answer(list, Output{Stdout: fixture(t, v, "plugin_list.json")}).
		Answer(coreVersionArgv, Output{Stdout: fixture(t, v, "core_version.txt")})
}

func TestListPlugins(t *testing.T) {
	for _, v := range []string{"3.0", "2.12"} {
		t.Run(v, func(t *testing.T) {
			r := pluginRunner(t, v)
			list, _, _ := pluginLists(v)

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, [][]string{cliInfoArgv, list, coreVersionArgv}, argvs(r),
				"the blocked update names a WordPress version")
			assert.Equal(t, 60*time.Second, r.Calls[1].Timeout)
			assert.NotContains(t, r.Calls[1].Argv, "--skip-plugins", "site code is loaded")
			assertNoSecrets(t, r)

			f := res.Facts
			require.NotNil(t, f.Plugins)
			assert.False(t, f.Plugins.MayBeBlocked)
			assert.Len(t, f.Plugins.Items, 7)
			assert.Contains(t, f.Plugins.Items, domain.Extension{Name: "akismet", Status: "inactive", Version: "5.0", UpdateVersion: "5.7.2"})
			assert.Contains(t, f.Plugins.Items, domain.Extension{Name: "acme-forms", Status: "active", Version: "1.4.0"},
				"a blocked update is not an installable one")
			assert.Contains(t, f.Plugins.Items, domain.Extension{Name: "acme-gallery", Status: "active", Version: "3.1.2"})
			assert.Contains(t, f.Plugins.Items, domain.Extension{Name: "advanced-cache.php", Status: "dropin"})
			assert.Equal(t, &domain.UpdateBlockFacts{Items: []domain.UpdateBlock{
				{Kind: "plugin", Name: "acme-forms", RequiresPHP: "8.4"},
			}}, f.PluginBlocks, "WordPress 7.2 meets the update's 6.5")
			assert.Equal(t, &domain.CodeLoadFacts{}, f.CodeLoad)
			assert.Empty(t, f.Missing)
			assert.Empty(t, f.Notices)

			assert.Equal(t, "6 plugins, 1 update, 1 blocked", res.Summary)
			lines := strings.Split(res.Content, "\n")
			assert.Equal(t, "6 plugins: 4 active, 2 inactive. 1 update available, 1 update blocked. "+
				"Also 1 drop-in, not counted above.", lines[0])
			assert.Contains(t, res.Content, "- acme-forms 1.4.0 (active): update 2.0.0 blocked: needs PHP 8.4\n")
			assert.Contains(t, res.Content, "- akismet 5.0 (inactive): update 5.7.2 available")
			assert.Contains(t, res.Content, "- acme-gallery 3.1.2 (active)\n")
			assert.Contains(t, res.Content, "- advanced-cache.php (dropin)")
		})
	}
}

func TestListPluginsOrdersWhatNeedsAttentionFirst(t *testing.T) {
	r := pluginRunner(t, "3.0")
	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)
	require.NoError(t, err)

	var names []string
	for _, line := range strings.Split(res.Content, "\n")[1:] {
		names = append(names, strings.Fields(line)[1])
	}
	assert.Equal(t, []string{
		"acme-forms", "akismet", // updates, in WP-CLI's order
		"acme-gallery", "cache-enabler", "wp-super-cache", // active
		"hello", "advanced-cache.php", // the rest
	}, names)
}

func TestListPluginsBlockNamesOnlyUnmetRequirements(t *testing.T) {
	// WP-CLI prints the requirements of an update, or of the installed version
	// when the update has none, whether the site meets them or not. The
	// fixture's WP-CLI runs PHP 8.3.38, and WordPress is 7.2.
	list := `[{"name":"acme-forms","status":"active","update":"unavailable","version":"1.4.0","update_version":"2.0.0","requires":"6.5","requires_php":"8.4"},
	{"name":"acme-seo","status":"active","update":"unavailable","version":"1.0","update_version":"3.1","requires":"7.3","requires_php":"8.2"},
	{"name":"acme-shop","status":"inactive","update":"unavailable","version":"1.0","update_version":"2.0","requires":"6.9.1","requires_php":""},
	{"name":"acme-odd","status":"inactive","update":"unavailable","version":"1.0","update_version":"2.0"}]`
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list}).
		Answer(coreVersionArgv, Output{Stdout: "7.2\n"})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, []domain.UpdateBlock{
		{Kind: "plugin", Name: "acme-forms", RequiresPHP: "8.4"},
		{Kind: "plugin", Name: "acme-seo", RequiresWP: "7.3"},
		{Kind: "plugin", Name: "acme-shop"},
		{Kind: "plugin", Name: "acme-odd"},
	}, res.Facts.PluginBlocks.Items)
	assert.Equal(t, 1, r.Count(coreVersionArgv), "the WordPress version is read once")
	assert.Contains(t, res.Content, "- acme-forms 1.4.0 (active): update 2.0.0 blocked: needs PHP 8.4\n")
	assert.Contains(t, res.Content, "- acme-seo 1.0 (active): update 3.1 blocked: needs WordPress 7.3\n")
	assert.Contains(t, res.Content, "- acme-shop 1.0 (inactive): update 2.0 blocked: the site meets the requirements WP-CLI printed (WordPress 6.9.1)")
	assert.Contains(t, res.Content, "- acme-odd 1.0 (inactive): update 2.0 blocked: no requirement was reported")
	assert.Equal(t, "4 plugins, 4 blocked", res.Summary)
}

func TestListPluginsBlockKeepsRequirementsItCantCheck(t *testing.T) {
	list := `[{"name":"acme-seo","status":"active","update":"unavailable","version":"1.0","update_version":"3.1","requires":"6.9","requires_php":"8.2"}]`
	r := newFakeRunner(t).
		Answer(cliInfoArgv, Output{Stdout: `{"wp_cli_version":"3.0.1"}`}).
		Answer(pluginListArgv, Output{Stdout: list}).
		Answer(coreVersionArgv, Output{ExitCode: 1, Stderr: "Error: no version"})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err, "the requirements are kept as printed")
	assert.Equal(t, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-seo", RequiresPHP: "8.2", RequiresWP: "6.9"}},
		res.Facts.PluginBlocks.Items)
	assert.Contains(t, res.Content, "update 3.1 blocked: needs PHP 8.2 and WordPress 6.9")
}

func TestListPluginsBlockOnAPreReleaseOfWordPress(t *testing.T) {
	// WP-CLI compares with PHP's version_compare, for which 7.3-RC1 comes
	// before 7.3.
	tests := []struct {
		site, requires string
		want           domain.UpdateBlock
	}{
		{"7.3-RC1", "7.3", domain.UpdateBlock{Kind: "plugin", Name: "acme-seo", RequiresWP: "7.3"}},
		{"7.3-RC1", "7.3.0", domain.UpdateBlock{Kind: "plugin", Name: "acme-seo", RequiresWP: "7.3.0"}},
		{"7.3-beta2", "7.3.1", domain.UpdateBlock{Kind: "plugin", Name: "acme-seo", RequiresWP: "7.3.1"}},
		{"7.3-RC1", "7.2", domain.UpdateBlock{Kind: "plugin", Name: "acme-seo"}},
		{"7.3-RC1", "7.2.9", domain.UpdateBlock{Kind: "plugin", Name: "acme-seo"}},
		{"7.3", "7.3", domain.UpdateBlock{Kind: "plugin", Name: "acme-seo"}},
	}
	for _, tt := range tests {
		t.Run(tt.site+" needs "+tt.requires, func(t *testing.T) {
			list := fmt.Sprintf(`[{"name":"acme-seo","status":"active","update":"unavailable","version":"1.0","update_version":"3.1","requires":%q}]`, tt.requires)
			r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list}).
				Answer(coreVersionArgv, Output{Stdout: tt.site + "\n"})

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, []domain.UpdateBlock{tt.want}, res.Facts.PluginBlocks.Items)
		})
	}
}

func TestListPluginsReusesTheWordPressVersionOfSiteInfo(t *testing.T) {
	list := `[{"name":"acme-forms","status":"active","update":"unavailable","version":"1.4.0","update_version":"2.0.0","requires":"6.5","requires_php":"8.4"}]`
	r := siteRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list})
	s := testSet(t, r)

	_, err := s.siteInfo().Execute(context.Background(), nil)
	require.NoError(t, err)
	res, err := s.listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-forms", RequiresPHP: "8.4"}}, res.Facts.PluginBlocks.Items)
	assert.Equal(t, 1, r.Count(coreVersionArgv))
}

func TestListPluginsOldWPCLI(t *testing.T) {
	r := pluginRunner(t, "2.10")

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	f := res.Facts
	require.NotNil(t, f.Plugins)
	assert.True(t, f.Plugins.MayBeBlocked)
	assert.Contains(t, f.Plugins.Items, domain.Extension{Name: "acme-forms", Status: "active", Version: "1.4.0", UpdateVersion: "2.0.0"})
	assert.Nil(t, f.PluginBlocks)
	assert.Equal(t, []domain.MissingFact{
		{Kind: domain.FactPluginBlocks, Failed: false, Reason: "WP-CLI version too old"},
	}, f.Missing)
	require.Len(t, f.Notices, 1)
	assert.Contains(t, f.Notices[0], oldWPCLINoticePattern)
	assert.Contains(t, f.Notices[0], "`wp cli update`")
	assert.Contains(t, f.Notices[0], "ask the host")
	assert.Contains(t, res.Content, "some updates may not be installable")
	assert.Equal(t, "6 plugins, 2 updates", res.Summary)
}

func TestOldWPCLINoticeIsTheSameForPluginsAndThemes(t *testing.T) {
	r := pluginRunner(t, "2.10").Answer(themeListArgv, Output{Stdout: fixture(t, "2.10", "theme_list.json")})
	s := testSet(t, r)

	p, err := s.listPlugins().Execute(context.Background(), nil)
	require.NoError(t, err)
	th, err := s.listThemes().Execute(context.Background(), nil)
	require.NoError(t, err)

	var facts domain.Facts
	facts.Merge(p.Facts)
	facts.Merge(th.Facts)
	assert.Equal(t, p.Facts.Notices, facts.Notices, "the notice appears once")
	assert.Len(t, facts.Notices, 1)
}

func TestListPluginsWPCLIVersionBoundary(t *testing.T) {
	for _, tt := range []struct {
		version string
		old     bool
	}{{"2.11.9", true}, {"2.12.0", false}, {"not-a-version", true}} {
		t.Run(tt.version, func(t *testing.T) {
			info := fmt.Sprintf(`{"wp_cli_version":%q,"php_version":"8.3.1"}`, tt.version)
			// A version that can't be read gets no --context.
			r := pluginRunner(t, "3.0").Answer(cliInfoArgv, Output{Stdout: info}).
				Answer(pluginList2Argv, Output{Stdout: fixture(t, "2.12", "plugin_list.json")}).
				Answer(acme.Args(true, "plugin", "list"), Output{Stdout: fixture(t, "2.12", "plugin_list.json")})
			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)
			require.NoError(t, err)
			assert.Equal(t, tt.old, res.Facts.Plugins.MayBeBlocked)
		})
	}
}

func TestListPluginsFailsWhenCLIInfoFails(t *testing.T) {
	r := newFakeRunner(t).Answer(cliInfoArgv, Output{ExitCode: 1, Stderr: "Error: no"})
	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)
	require.Error(t, err)
	assert.Equal(t, 0, r.Count(pluginListArgv), "the list is not read without knowing the WP-CLI version")
	assert.Nil(t, res.Facts.Plugins)
}

func TestListPluginsFatal(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			list, noCode, _ := pluginLists(v)
			r := pluginRunner(t, v).
				Answer(list, errorFixture(t, v, "error_fatal.txt")).
				Answer(noCode, Output{Stdout: fixture(t, v, "plugin_list.json")})

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.NoError(t, err)
			if v == "2.10" {
				assert.Equal(t, [][]string{cliInfoArgv, list, noCode}, argvs(r),
					"WP-CLI 2.10 reports no blocked update, so no requirement to check")
			} else {
				assert.Equal(t, [][]string{cliInfoArgv, list, noCode, coreVersionArgv}, argvs(r),
					"the blocked update names a WordPress version")
			}
			assert.Equal(t, 60*time.Second, r.Calls[2].Timeout)
			require.NotNil(t, res.Facts.CodeLoad)
			assert.Contains(t, res.Facts.CodeLoad.FatalError, "Call to undefined function acme_fatal_demo_missing_function()")
			assert.NotContains(t, res.Facts.CodeLoad.FatalError, "Plugin or theme code may be broken")
			require.NotNil(t, res.Facts.Plugins)
			assert.Len(t, res.Facts.Plugins.Items, 7)
			assert.Contains(t, res.Content, "The site's code crashes when WordPress loads: Uncaught Error: Call to undefined function")
			assert.Contains(t, res.Content, "updates of commercial plugins may be missing")
			assert.Contains(t, res.Summary, "site code crashes")
		})
	}
}

// retryOutcomes are the ways the retry without site code can go wrong.
var retryOutcomes = []struct {
	name string
	// answer is set for a command that ran, err for one that did not.
	answer Output
	err    error
	// endsRun is true for outcomes that end the run, which come back as errors.
	endsRun  bool
	wantKind domain.ErrorKind
	wantText string
}{
	{name: "timeout", answer: Output{ExitCode: 124}, wantKind: domain.KindTimeout, wantText: "did not finish"},
	{name: "killed by host", answer: Output{ExitCode: 137}, wantKind: domain.KindKilledByHost, wantText: "host killed"},
	{name: "plain failure", answer: Output{ExitCode: 1, Stderr: "Error: database is gone"}, wantKind: domain.KindFailed, wantText: "database is gone"},
	{name: "undecodable output", answer: Output{Stdout: "<html>maintenance</html>"}, wantKind: domain.KindFailed, wantText: "no JSON"},
	{
		name: "connection lost", err: &domain.ToolError{Kind: domain.KindConnectionLost, Message: "ssh gone"},
		endsRun: true, wantKind: domain.KindConnectionLost, wantText: "ssh gone",
	},
	{name: "cancelled context", err: context.Canceled, endsRun: true, wantKind: domain.KindFailed, wantText: "context canceled"},
}

func TestListPluginsRetryFails(t *testing.T) {
	for _, tt := range retryOutcomes {
		t.Run(tt.name, func(t *testing.T) {
			r := pluginRunner(t, "3.0").Answer(pluginListArgv, errorFixture(t, "3.0", "error_fatal.txt"))
			if tt.err != nil {
				r.Fail(pluginListNoCodeArgv, tt.err)
			} else {
				r.Answer(pluginListNoCodeArgv, tt.answer)
			}

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			if tt.endsRun {
				require.Error(t, err)
				assert.Equal(t, tt.wantKind, domain.KindOf(err))
				assert.Contains(t, err.Error(), tt.wantText)
				assert.Equal(t, domain.Facts{}, res.Facts, "a tool returns a result or an error, never both")
				return
			}
			require.NoError(t, err, "the crash is a finding, so the tool succeeds")
			require.NotNil(t, res.Facts.CodeLoad)
			assert.Contains(t, res.Facts.CodeLoad.FatalError, "acme_fatal_demo_missing_function")
			assert.Nil(t, res.Facts.Plugins)
			assert.Nil(t, res.Facts.PluginBlocks)
			require.Len(t, res.Facts.Missing, 2)
			for _, m := range res.Facts.Missing {
				assert.Contains(t, []domain.FactKind{domain.FactPlugins, domain.FactPluginBlocks}, m.Kind)
				assert.True(t, m.Failed)
				assert.Contains(t, m.Reason, tt.wantText, "the retry's error, not the crash")
				assert.NotContains(t, m.Reason, "PHP fatal error")
			}
			assert.Contains(t, res.Content, "The site's code crashes when WordPress loads: Uncaught Error: Call to undefined function")
			assert.Contains(t, res.Content, "could not be read without site code either")
			assert.Contains(t, res.Content, tt.wantText)
			assert.Contains(t, res.Summary, "site code crashes")

			var stored domain.Facts
			stored.Merge(res.Facts)
			assert.True(t, stored.Has(domain.FactCodeLoad))
		})
	}
}

func TestListPluginsDoesNotRetryOtherErrors(t *testing.T) {
	tests := []struct {
		name string
		out  Output
		err  error
		kind domain.ErrorKind
	}{
		{name: "timeout", out: Output{ExitCode: 124}, kind: domain.KindTimeout},
		{name: "killed", out: Output{ExitCode: 137}, kind: domain.KindKilledByHost},
		{name: "plain failure", out: Output{ExitCode: 1, Stderr: "Error: nope"}, kind: domain.KindFailed},
		{name: "connection lost", err: &domain.ToolError{Kind: domain.KindConnectionLost, Message: "gone"}, kind: domain.KindConnectionLost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := pluginRunner(t, "3.0")
			if tt.err != nil {
				r.Fail(pluginListArgv, tt.err)
			} else {
				r.Answer(pluginListArgv, tt.out)
			}

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.Error(t, err)
			assert.Equal(t, tt.kind, domain.KindOf(err))
			assert.Equal(t, 0, r.Count(pluginListNoCodeArgv))
			assert.Nil(t, res.Facts.CodeLoad, "code load stays unset: the tool's kinds are marked failed")
			assert.Nil(t, res.Facts.Plugins)
		})
	}
}

func TestListPluginsStrictMode(t *testing.T) {
	r := newFakeRunner(t).
		Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")}).
		Answer(pluginListStrictArgv, Output{Stdout: fixture(t, "3.0", "plugin_list.json")}).
		Answer(coreVersionArgv, Output{Stdout: fixture(t, "3.0", "core_version.txt")})

	res, err := strictSet(r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, [][]string{cliInfoArgv, pluginListStrictArgv, coreVersionArgv}, argvs(r))
	assert.Nil(t, res.Facts.CodeLoad)
	assert.Equal(t, []domain.MissingFact{{
		Kind: domain.FactCodeLoad, Failed: false, Reason: "turned off by --strict-read-only: site code is not loaded",
	}}, res.Facts.Missing)
	assert.Equal(t, []string{"Update data may be stale: --strict-read-only skips the update check."}, res.Facts.Notices)
	assert.NotNil(t, res.Facts.Plugins)
	assert.NotNil(t, res.Facts.PluginBlocks)
}

func TestListPluginsStrictFatalIsNotRetried(t *testing.T) {
	r := newFakeRunner(t).
		Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")}).
		Answer(pluginListStrictArgv, errorFixture(t, "3.0", "error_fatal.txt"))

	_, err := strictSet(r).listPlugins().Execute(context.Background(), nil)

	require.Error(t, err)
	assert.Equal(t, domain.KindSiteFatal, domain.KindOf(err))
	assert.Len(t, r.Calls, 2)
}

func TestListPluginsBadOutput(t *testing.T) {
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: `{"name":"x"}`})
	_, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)
	require.Error(t, err)
}

func TestListPluginsLimitsTheList(t *testing.T) {
	var rows []string
	for i := range 400 {
		rows = append(rows, fmt.Sprintf(`{"name":"acme-plugin-%03d","status":"inactive","update":"none","version":"1.%d","update_version":""}`, i, i))
	}
	rows = append(rows, `{"name":"zz-last","status":"inactive","update":"available","version":"1.0","update_version":"2.0"}`)
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: "[" + strings.Join(rows, ",") + "]"})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Len(t, res.Facts.Plugins.Items, 401, "facts are never cut")
	assert.Less(t, len(res.Content), 8300)
	assert.Contains(t, res.Content, "more not shown")
	assert.Contains(t, res.Content, "- zz-last 1.0 (inactive): update 2.0 available", "what needs attention is kept")
	assert.True(t, strings.HasPrefix(res.Content, "401 plugins: 401 inactive. 1 update available."))
}

func TestListPluginsSkipsNoise(t *testing.T) {
	out := "PHP Warning:  Undefined variable $x in /x.php on line 3\n" + fixture(t, "3.0", "plugin_list.json")
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: out})
	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)
	require.NoError(t, err)
	assert.Len(t, res.Facts.Plugins.Items, 7)
}

func TestListPluginsToleratesOddColumns(t *testing.T) {
	list := `[
	{"name":"acme-num","status":"active","update":"available","version":5.1,"update_version":6,"requires":null,"requires_php":7.4},
	{"name":"acme-bool","status":"inactive","update":"unavailable","version":true,"update_version":false,"requires":false,"requires_php":"8.4"},
	{"name":"acme-ok","status":"active","update":"none","version":"1.0","update_version":""}]`
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err, "one odd row does not lose the list")
	assert.Equal(t, []domain.Extension{
		{Name: "acme-num", Status: "active", Version: "5.1", UpdateVersion: "6"},
		{Name: "acme-bool", Status: "inactive"},
		{Name: "acme-ok", Status: "active", Version: "1.0"},
	}, res.Facts.Plugins.Items)
	assert.Equal(t, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-bool", RequiresPHP: "8.4"}}, res.Facts.PluginBlocks.Items)
}

func TestListPluginsShowsUnknownUpdateStatus(t *testing.T) {
	list := `[{"name":"acme-odd","status":"active","update":"version higher than expected","version":"1.0","update_version":""},
	{"name":"acme-none","status":"active","update":"none","version":"1.0","update_version":""},
	{"name":"acme-mu","status":"must-use","update":false,"version":"","update_version":""}]`
	r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: list})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Contains(t, res.Content, `- acme-odd 1.0 (active): update status "version higher than expected"`)
	assert.Contains(t, res.Content, "- acme-none 1.0 (active)\n")
	assert.NotContains(t, res.Content, "acme-mu (must-use): update")
	assert.Equal(t, "2 plugins: 2 active. Also 1 must-use, not counted above.", strings.Split(res.Content, "\n")[0],
		"the fixtures have no must-use plugin to count")
	assert.Empty(t, res.Facts.Plugins.Items[0].UpdateVersion)
}

func TestListPluginsUnknownWPCLIVersion(t *testing.T) {
	info := `{"wp_cli_version":"not-a-version","php_version":"8.3.1"}`
	// A version that can't be read gets no --context.
	r := pluginRunner(t, "3.0").Answer(cliInfoArgv, Output{Stdout: info}).
		Answer(acme.Args(true, "plugin", "list"), Output{Stdout: fixture(t, "2.12", "plugin_list.json")})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.True(t, res.Facts.Plugins.MayBeBlocked)
	require.Len(t, res.Facts.Notices, 1)
	assert.Contains(t, res.Facts.Notices[0], "The WP-CLI version is unknown")
	assert.NotContains(t, res.Facts.Notices[0], "not-a-version")
	assert.Contains(t, res.Facts.Notices[0], "`wp cli update`")
}

// WP-CLI marks the update of a premium plugin unavailable when the update
// check holds it back, for example when its license is not active, even if the
// site meets every requirement (WP-CLI 2.12 and 3.0, Plugin_Command: a plugin
// in no_update with a newer version). WP-CLI 2.10 has no such state: it prints
// "update": "none", so the list can't show the update at all.
func TestListPluginsPremiumUpdateHeldBack(t *testing.T) {
	// The fixtures' WP-CLI runs PHP 8.3.38 and WordPress is 7.2, so the
	// plugin's requirements are met.
	held := `[{"name":"acme-pro","status":"active","update":"unavailable","version":"2.1.0","update_version":"2.2.0","auto_update":"off","requires":"6.0","requires_php":"7.4"}]`
	none := `[{"name":"acme-pro","status":"active","update":"none","version":"2.1.0","update_version":"","auto_update":"off"}]`
	tests := []struct {
		version, list string
		wantBlocks    []domain.UpdateBlock
		wantMayBe     bool
	}{
		{"3.0", held, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-pro"}}, false},
		{"2.12", held, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-pro"}}, false},
		{"2.10", none, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			list, _, _ := pluginLists(tt.version)
			r := pluginRunner(t, tt.version).Answer(list, Output{Stdout: tt.list}).
				Answer(coreVersionArgv, Output{Stdout: "7.2\n"})

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, tt.wantMayBe, res.Facts.Plugins.MayBeBlocked)
			if tt.wantMayBe {
				assert.Nil(t, res.Facts.PluginBlocks, "WP-CLI 2.10 can't tell, so blocked updates are not evaluated")
				return
			}
			assert.Equal(t, tt.wantBlocks, res.Facts.PluginBlocks.Items, "the met requirements are not part of the block")
			assert.Contains(t, res.Content, "- acme-pro 2.1.0 (active): update 2.2.0 blocked: the site meets the requirements WP-CLI printed (PHP 7.4 and WordPress 6.0)")
		})
	}
}

// TestListPluginsAsksWPCLI3WhyAnUpdateIsUnavailable checks which WP-CLI
// versions are asked for update_unavailable_reason. 3.0 reports it per row.
// 2.12 has the field, but names a WordPress version for every held-back
// update and can carry a reason over from the row before, and 2.10 has no
// such field: their lists keep the default columns.
func TestListPluginsAsksWPCLI3WhyAnUpdateIsUnavailable(t *testing.T) {
	tests := []struct {
		version string
		want    []string
	}{
		{"3.0.0", pluginListArgv},
		{"3.0.1", pluginListArgv},
		{"3.1.0-alpha-1a2b3c4", pluginListArgv},
		{"2.12.0", pluginList2Argv},
		{"2.10.0", pluginList2Argv},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			info := fmt.Sprintf(`{"wp_cli_version":%q,"php_version":"8.3.38"}`, tt.version)
			r := newFakeRunner(t).Answer(cliInfoArgv, Output{Stdout: info}).
				Answer(tt.want, Output{Stdout: `[{"name":"acme-ok","status":"active","update":"none","version":"1.0","update_version":""}]`})

			_, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, [][]string{cliInfoArgv, tt.want}, argvs(r))
		})
	}
}

// TestListPluginsReadsWPCLI3sReason checks each reason that WP-CLI 3.0 gives
// for an unavailable plugin update (Plugin_Command::get_item_list): an
// update's PHP requirement, and for an update that the update check holds
// back, the WordPress requirement, no download package, or neither. The
// fixtures' WP-CLI runs PHP 8.3.38, and WordPress is 7.2.
func TestListPluginsReadsWPCLI3sReason(t *testing.T) {
	const noPackage = "Update file not provided. Contact author for more details"
	row := func(requires, requiresPHP, reason string) string {
		return fmt.Sprintf(`[{"name":"acme-pro","status":"active","update":"unavailable","version":"2.1.0","update_version":"2.2.0",`+
			`"requires":%q,"requires_php":%q,"update_unavailable_reason":%q}]`, requires, requiresPHP, reason)
	}
	tests := []struct {
		name     string
		list     string
		want     domain.UpdateBlock
		wantLine string
	}{
		{
			"PHP requirement", row("6.0", "8.4", "This update requires PHP version 8.4, but the version installed is 8.3.38."),
			domain.UpdateBlock{Kind: "plugin", Name: "acme-pro", RequiresPHP: "8.4"},
			"- acme-pro 2.1.0 (active): update 2.2.0 blocked: needs PHP 8.4",
		},
		{
			"WordPress requirement", row("7.3", "7.4", "This update requires WordPress version 7.3, but the version installed is 7.2."),
			domain.UpdateBlock{Kind: "plugin", Name: "acme-pro", RequiresWP: "7.3"},
			"- acme-pro 2.1.0 (active): update 2.2.0 blocked: needs WordPress 7.3",
		},
		{
			"no download package", row("6.0", "7.4", noPackage),
			domain.UpdateBlock{Kind: "plugin", Name: "acme-pro", NoPackage: true},
			"- acme-pro 2.1.0 (active): update 2.2.0 blocked: the site meets the requirements WP-CLI printed (PHP 7.4 and WordPress 6.0); " +
				`no update file is provided (WP-CLI: "Update file not provided")`,
		},
		{
			// WP-CLI checks a held-back update's WordPress requirement, but
			// not its PHP one, before the package.
			"no download package and a PHP requirement", row("6.0", "8.4", noPackage),
			domain.UpdateBlock{Kind: "plugin", Name: "acme-pro", RequiresPHP: "8.4", NoPackage: true},
			`- acme-pro 2.1.0 (active): update 2.2.0 blocked: needs PHP 8.4; no update file is provided (WP-CLI: "Update file not provided")`,
		},
		{
			"held back with a package", row("6.0", "7.4", "Update not available"),
			domain.UpdateBlock{Kind: "plugin", Name: "acme-pro"},
			"- acme-pro 2.1.0 (active): update 2.2.0 blocked: the site meets the requirements WP-CLI printed (PHP 7.4 and WordPress 6.0)",
		},
		{
			"no reason", row("6.0", "7.4", ""),
			domain.UpdateBlock{Kind: "plugin", Name: "acme-pro"},
			"- acme-pro 2.1.0 (active): update 2.2.0 blocked: the site meets the requirements WP-CLI printed (PHP 7.4 and WordPress 6.0)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := pluginRunner(t, "3.0").Answer(pluginListArgv, Output{Stdout: tt.list}).
				Answer(coreVersionArgv, Output{Stdout: "7.2\n"})

			res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, []domain.UpdateBlock{tt.want}, res.Facts.PluginBlocks.Items)
			assert.Equal(t, tt.wantLine, strings.Split(res.Content, "\n")[1])
		})
	}
}

// TestListPluginsIgnoresTheReasonBeforeWPCLI3 checks that a reason in the list
// of an older WP-CLI, such as a 2.12 reason carried over from the row before,
// changes nothing.
func TestListPluginsIgnoresTheReasonBeforeWPCLI3(t *testing.T) {
	list := `[{"name":"acme-pro","status":"active","update":"unavailable","version":"2.1.0","update_version":"2.2.0",` +
		`"requires":"6.0","requires_php":"7.4","update_unavailable_reason":"Update file not provided. Contact author for more details"}]`
	r := pluginRunner(t, "2.12").Answer(pluginList2Argv, Output{Stdout: list}).
		Answer(coreVersionArgv, Output{Stdout: "7.2\n"})

	res, err := testSet(t, r).listPlugins().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, []domain.UpdateBlock{{Kind: "plugin", Name: "acme-pro"}}, res.Facts.PluginBlocks.Items)
	assert.NotContains(t, res.Content, "Update file not provided")
}
