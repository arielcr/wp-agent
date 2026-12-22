package tools

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func themeRunner(t *testing.T, v string) *fakeRunner {
	t.Helper()
	return newFakeRunner(t).
		Answer(cliInfoArgv, Output{Stdout: fixture(t, v, "cli_info.json")}).
		Answer(themeListArgv, Output{Stdout: fixture(t, v, "theme_list.json")})
}

func TestListThemes(t *testing.T) {
	for _, v := range []string{"3.0", "2.12"} {
		t.Run(v, func(t *testing.T) {
			r := themeRunner(t, v)

			res, err := testSet(t, r).listThemes().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, [][]string{cliInfoArgv, themeListArgv}, argvs(r))
			assert.Equal(t, 60*time.Second, r.Calls[1].Timeout)
			f := res.Facts
			require.NotNil(t, f.Themes)
			assert.False(t, f.Themes.MayBeBlocked)
			assert.Equal(t, []domain.Extension{
				{Name: "acme-theme", Status: "inactive", Version: "2.3.1"},
				{Name: "ipsum", Status: "active", Version: "1.0"},
				{Name: "twentytwentyfive", Status: "inactive", Version: "1.6"},
				{Name: "twentytwentyfour", Status: "inactive", Version: "1.7"},
				{Name: "twentytwentythree", Status: "inactive", Version: "1.8"},
			}, f.Themes.Items)
			assert.Equal(t, &domain.UpdateBlockFacts{}, f.ThemeBlocks)
			assert.Nil(t, f.CodeLoad, "list_themes never sets CodeLoad")
			assert.Empty(t, f.Missing)
			assert.Equal(t, "5 themes", res.Summary)
			assert.Contains(t, res.Content, "5 themes: 1 active, 4 inactive.")
			assert.Contains(t, res.Content, "- ipsum 1.0 (active)")
			assert.Contains(t, res.Content, "- acme-theme 2.3.1 (inactive)")
		})
	}
}

func TestListThemesBlockedAndAvailable(t *testing.T) {
	list := `[{"name":"acme-theme","status":"active","update":"unavailable","version":"1.0","update_version":"2.0","requires":"6.5","requires_php":"8.4"},
	{"name":"acme-child","status":"parent","update":"available","version":"1.0","update_version":"1.1"}]`
	r := themeRunner(t, "3.0").Answer(themeListArgv, Output{Stdout: list}).
		Answer(coreVersionArgv, Output{Stdout: "7.2\n"})

	res, err := testSet(t, r).listThemes().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, []domain.UpdateBlock{{Kind: "theme", Name: "acme-theme", RequiresPHP: "8.4"}}, res.Facts.ThemeBlocks.Items,
		"WordPress 7.2 meets the update's 6.5")
	assert.Equal(t, "2 themes, 1 update, 1 blocked", res.Summary)
	assert.Contains(t, res.Content, "- acme-theme 1.0 (active): update 2.0 blocked: needs PHP 8.4\n")
	assert.Contains(t, res.Content, "2 themes: 1 active, 1 other.")
}

func TestListThemesOldWPCLI(t *testing.T) {
	r := themeRunner(t, "2.10")

	res, err := testSet(t, r).listThemes().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.True(t, res.Facts.Themes.MayBeBlocked)
	assert.Nil(t, res.Facts.ThemeBlocks)
	assert.Equal(t, []domain.MissingFact{{Kind: domain.FactThemeBlocks, Failed: false, Reason: "WP-CLI version too old"}}, res.Facts.Missing)
	require.Len(t, res.Facts.Notices, 1)
	assert.Contains(t, res.Facts.Notices[0], oldWPCLINoticePattern)
}

func TestListThemesFatalRetriesWithoutTouchingCodeLoad(t *testing.T) {
	r := themeRunner(t, "3.0").
		Answer(themeListArgv, errorFixture(t, "3.0", "error_fatal.txt")).
		Answer(themeListNoCodeArgv, Output{Stdout: fixture(t, "3.0", "theme_list.json")})

	res, err := testSet(t, r).listThemes().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, [][]string{cliInfoArgv, themeListArgv, themeListNoCodeArgv}, argvs(r))
	assert.Nil(t, res.Facts.CodeLoad)
	assert.Len(t, res.Facts.Themes.Items, 5)
	assert.Contains(t, res.Content, "The site's code crashes when WordPress loads")
	assert.Contains(t, res.Content, "updates of commercial themes may be missing")
}

func TestListThemesRetryFails(t *testing.T) {
	for _, tt := range retryOutcomes {
		t.Run(tt.name, func(t *testing.T) {
			r := themeRunner(t, "3.0").Answer(themeListArgv, errorFixture(t, "3.0", "error_fatal.txt"))
			if tt.err != nil {
				r.Fail(themeListNoCodeArgv, tt.err)
			} else {
				r.Answer(themeListNoCodeArgv, tt.answer)
			}

			res, err := testSet(t, r).listThemes().Execute(context.Background(), nil)

			require.Error(t, err, "the retry's error is returned")
			assert.Equal(t, tt.wantKind, domain.KindOf(err))
			assert.Contains(t, err.Error(), tt.wantText)
			assert.NotContains(t, err.Error(), "PHP fatal error", "the crash is list_plugins's finding")
			assert.Equal(t, domain.Facts{}, res.Facts)
		})
	}
}

func TestListThemesTimeoutIsNotRetried(t *testing.T) {
	r := themeRunner(t, "3.0").Answer(themeListArgv, Output{ExitCode: 124})
	_, err := testSet(t, r).listThemes().Execute(context.Background(), nil)
	require.Error(t, err)
	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.Len(t, r.Calls, 2)
}

func TestListThemesStrictMode(t *testing.T) {
	r := newFakeRunner(t).
		Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")}).
		Answer(themeListStrictArgv, Output{Stdout: fixture(t, "3.0", "theme_list.json")})

	res, err := strictSet(r).listThemes().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, [][]string{cliInfoArgv, themeListStrictArgv}, argvs(r))
	assert.Empty(t, res.Facts.Missing, "themes have no code load fact")
	assert.Equal(t, []string{"Update data may be stale: --strict-read-only skips the update check."}, res.Facts.Notices)
}

func TestListThemesFailsWhenCLIInfoFails(t *testing.T) {
	r := newFakeRunner(t).Fail(cliInfoArgv, &domain.ToolError{Kind: domain.KindConnectionLost, Message: "gone"})
	_, err := testSet(t, r).listThemes().Execute(context.Background(), nil)
	require.Error(t, err)
	assert.Equal(t, domain.KindConnectionLost, domain.KindOf(err))
}

// WP-CLI marks a theme update unavailable only for a PHP or WordPress
// requirement (ParseThemeNameInput, 2.12 and 3.0), so a theme whose printed
// requirements are met is an edge case, such as a version string WP-CLI
// compares differently. It is still reported as blocked, with no requirement.
func TestListThemesBlockWithMetRequirements(t *testing.T) {
	list := `[{"name":"acme-theme","status":"active","update":"unavailable","version":"1.0","update_version":"2.0","auto_update":"off","requires":"6.0","requires_php":"7.4"}]`
	for _, v := range []string{"3.0", "2.12"} {
		t.Run(v, func(t *testing.T) {
			r := themeRunner(t, v).Answer(themeListArgv, Output{Stdout: list}).
				Answer(coreVersionArgv, Output{Stdout: "7.2\n"})

			res, err := testSet(t, r).listThemes().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Equal(t, []domain.UpdateBlock{{Kind: "theme", Name: "acme-theme"}}, res.Facts.ThemeBlocks.Items)
		})
	}
}
