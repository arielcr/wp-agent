package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

var coreCheckArgv = acme.Args(false, "core", "check-update")

// coreUpdatesJSON is what "wp core check-update --format=json" prints when
// updates exist. The captured fixtures are from an up-to-date site.
const coreUpdatesJSON = `[
 {"version":"7.2.1","update_type":"minor","package_url":"https://downloads.wordpress.org/release/wordpress-7.2.1.zip"},
 {"version":"8.0","update_type":"major","package_url":"https://downloads.wordpress.org/release/wordpress-8.0.zip"}]`

func TestCheckCoreUpdates(t *testing.T) {
	tests := []struct {
		name        string
		out         string
		want        []domain.CoreUpdate
		wantContent string
		wantSummary string
	}{
		{
			name: "updates", out: coreUpdatesJSON,
			want:        []domain.CoreUpdate{{Version: "7.2.1", Type: "minor"}, {Version: "8.0", Type: "major"}},
			wantContent: "2 updates available: 7.2.1 (minor), 8.0 (major)", wantSummary: "2 updates",
		},
		{
			name: "one update", out: `[{"version":"7.2.1","update_type":"minor","package_url":"x"}]`,
			want:        []domain.CoreUpdate{{Version: "7.2.1", Type: "minor"}},
			wantContent: "1 update available: 7.2.1 (minor)", wantSummary: "1 update",
		},
		{name: "empty list", out: "[]", wantContent: "up to date", wantSummary: "up to date"},
		{name: "empty output from old WP-CLI", out: "", wantContent: "up to date", wantSummary: "up to date"},
		{name: "blank output", out: "\n", wantContent: "up to date", wantSummary: "up to date"},
		{name: "Success alone", out: "Success: WordPress is at the latest version.\n", wantContent: "up to date", wantSummary: "up to date"},
		{name: "Success after a banner", out: loginBanner + "Success: WordPress is at the latest version.\n", wantContent: "up to date", wantSummary: "up to date"},
		{
			name: "login banner before updates", out: loginBanner + coreUpdatesJSON,
			want:        []domain.CoreUpdate{{Version: "7.2.1", Type: "minor"}, {Version: "8.0", Type: "major"}},
			wantContent: "2 updates available", wantSummary: "2 updates",
		},
		{
			name: "BOM before an update", out: "\ufeff" + `[{"version":"8.0","update_type":"major","package_url":"x"}]`,
			want:        []domain.CoreUpdate{{Version: "8.0", Type: "major"}},
			wantContent: "1 update available: 8.0 (major)", wantSummary: "1 update",
		},
		{name: "BOM before an empty list", out: "\ufeff[]\n", wantContent: "up to date", wantSummary: "up to date"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t).Answer(coreCheckArgv, Output{Stdout: tt.out})

			res, err := testSet(t, r).coreUpdates().Execute(context.Background(), nil)

			require.NoError(t, err)
			require.NotNil(t, res.Facts.CoreUpdates)
			assert.Equal(t, tt.want, res.Facts.CoreUpdates.Updates)
			assert.Empty(t, res.Facts.Missing)
			assert.Contains(t, res.Content, tt.wantContent)
			assert.Equal(t, tt.wantSummary, res.Summary)
			assert.Equal(t, [][]string{coreCheckArgv}, argvs(r))
		})
	}
}

func TestCheckCoreUpdatesFixtures(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			r := newFakeRunner(t).Answer(coreCheckArgv, Output{Stdout: fixture(t, v, "core_check_update.json")})
			res, err := testSet(t, r).coreUpdates().Execute(context.Background(), nil)
			require.NoError(t, err)
			assert.Empty(t, res.Facts.CoreUpdates.Updates)
		})
	}
}

func TestCheckCoreUpdatesErrors(t *testing.T) {
	t.Run("command failure", func(t *testing.T) {
		r := newFakeRunner(t).Answer(coreCheckArgv, Output{ExitCode: 1, Stderr: "Error: no network"})
		res, err := testSet(t, r).coreUpdates().Execute(context.Background(), nil)
		require.Error(t, err)
		assert.Nil(t, res.Facts.CoreUpdates)
	})
	// Never "up to date" without clear evidence: an update could be hidden in
	// what didn't parse, or in output that says nothing.
	const looksLikeJSON = "printed a line that looks like JSON but isn't"
	for _, tt := range []struct{ name, out, want string }{
		{"JSON of another shape", `{"version":"8.0"}`, "decode wp-cli JSON"},
		{"cut JSON", `[{"version":"8.0","update_type":"major"`, looksLikeJSON},
		{"cut JSON after a banner", loginBanner + `[{"version":"8.0",`, looksLikeJSON},
		{"an opening bracket", "[\n", looksLikeJSON},
		{"a lone warning", "PHP Warning:  Undefined variable $x in /srv/acme/a.php on line 3\n", `first line: "PHP Warning:  Undefined variable $x`},
		{
			"a warning before Success", "[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom\nSuccess: WordPress is at the latest version.\n",
			looksLikeJSON + `: "[21-Dec-2026 10:00:00 UTC] PHP Warning:  boom"`,
		},
		{"a login banner and nothing else", loginBanner, `first line: "Welcome to acme hosting`},
		{"Success in a longer line", "Note: Success: WordPress is at the latest version.\n", `first line: "Note: Success`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner(t).Answer(coreCheckArgv, Output{Stdout: tt.out})
			res, err := testSet(t, r).coreUpdates().Execute(context.Background(), nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Nil(t, res.Facts.CoreUpdates)
		})
	}
}

func TestCheckCoreUpdatesStrictRunsNothing(t *testing.T) {
	r := newFakeRunner(t)

	res, err := strictSet(r).coreUpdates().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Empty(t, r.Calls)
	assert.Nil(t, res.Facts.CoreUpdates)
	assert.Equal(t, []domain.MissingFact{{
		Kind: domain.FactCoreUpdates, Failed: false, Reason: "turned off by --strict-read-only",
	}}, res.Facts.Missing)
	assert.Contains(t, res.Content, "--strict-read-only")
	assert.Equal(t, "turned off by --strict-read-only", res.Summary)
	assert.True(t, res.NotRun)
}
