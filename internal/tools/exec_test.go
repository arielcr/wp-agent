package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/wpcli"
)

func testSet(t *testing.T, r Runner) *Set {
	t.Helper()
	return New(Env{Runner: r, WP: wpcli.Builder{Bin: "wp", Path: "/srv/acme"}})
}

func TestErrorFixturesParse(t *testing.T) {
	for _, v := range wpVersions {
		out := errorFixture(t, v, "error_not_wordpress.txt")
		assert.Equal(t, 1, out.ExitCode)
		assert.Empty(t, out.Stdout)
		assert.Contains(t, out.Stderr, "This does not seem to be a WordPress installation")
	}
}

func TestSiteFatalMessageEndsInOnePeriod(t *testing.T) {
	argv := []string{"wp", "x"}
	for _, stderr := range []string{
		"Error: There has been a critical error on this website.",
		"PHP Fatal error:  Uncaught Error: boom.",
	} {
		s := testSet(t, newFakeRunner(t).Answer(argv, Output{ExitCode: 1, Stderr: stderr}))
		_, err := s.run(context.Background(), Command{Argv: argv})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "..")
		assert.Contains(t, err.Error(), ". Plugin or theme code may be broken.")
	}
}

func TestExecMapsExitCodes(t *testing.T) {
	const fatal = "PHP Fatal error:  Uncaught Error: boom in /x.php:4"
	tests := []struct {
		name     string
		out      Output
		wantKind domain.ErrorKind
		wantMsg  []string
	}{
		{name: "success", out: Output{Stdout: "ok"}},
		{name: "success even if it mentions an error", out: Output{Stdout: "ok", Stderr: fatal}},
		{name: "timeout 124", out: Output{ExitCode: 124}, wantKind: domain.KindTimeout},
		{name: "timeout 143", out: Output{ExitCode: 143}, wantKind: domain.KindTimeout},
		{name: "killed 137", out: Output{ExitCode: 137}, wantKind: domain.KindKilledByHost, wantMsg: []string{"hosting"}},
		{name: "not found 127", out: Output{ExitCode: 127}, wantKind: domain.KindFailed, wantMsg: []string{"wp_path"}},
		{name: "fatal with 1", out: Output{ExitCode: 1, Stderr: fatal}, wantKind: domain.KindSiteFatal, wantMsg: []string{"boom"}},
		{name: "fatal with 255", out: Output{ExitCode: 255, Stderr: fatal}, wantKind: domain.KindSiteFatal},
		{name: "fatal in stdout", out: Output{ExitCode: 2, Stdout: "Fatal error: x"}, wantKind: domain.KindSiteFatal},
		{name: "255 without fatal", out: Output{ExitCode: 255}, wantKind: domain.KindKilledByHost, wantMsg: []string{"hosting"}},
		{
			name:     "plain failure quotes first stderr line",
			out:      Output{ExitCode: 1, Stderr: "\nError: Plugin 'x' not found.\nsecond"},
			wantKind: domain.KindFailed,
			wantMsg:  []string{"Plugin 'x' not found"},
		},
		{
			name:     "long stderr is cut",
			out:      Output{ExitCode: 1, Stderr: "Error: " + strings.Repeat("y", 500)},
			wantKind: domain.KindFailed,
		},
		{name: "other code", out: Output{ExitCode: 9}, wantKind: domain.KindFailed, wantMsg: []string{"9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			argv := []string{"wp", "x"}
			s := testSet(t, newFakeRunner(t).Answer(argv, tt.out))
			got, err := s.run(context.Background(), Command{Argv: argv})
			if tt.wantKind == "" {
				require.NoError(t, err)
				assert.Equal(t, tt.out.Stdout, got.Stdout)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tt.wantKind, domain.KindOf(err))
			for _, m := range tt.wantMsg {
				assert.Contains(t, err.Error(), m)
			}
			assert.Less(t, len(err.Error()), 700)
		})
	}
}

func TestExecErrorFixtures(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			argv := []string{"wp", "x"}
			cases := []struct {
				fixture string
				kind    domain.ErrorKind
				msg     string
			}{
				{"error_fatal.txt", domain.KindSiteFatal, "Call to undefined function"},
				{"error_not_wordpress.txt", domain.KindFailed, "/srv/acme"},
				{"error_root.txt", domain.KindFailed, "owns the site"},
			}
			for _, c := range cases {
				s := testSet(t, newFakeRunner(t).Answer(argv, errorFixture(t, v, c.fixture)))
				_, err := s.run(context.Background(), Command{Argv: argv})
				require.Error(t, err, c.fixture)
				assert.Equal(t, c.kind, domain.KindOf(err), c.fixture)
				assert.Contains(t, err.Error(), c.msg, c.fixture)
				assert.Less(t, len(err.Error()), 700, c.fixture)
			}
		})
	}
}

func TestExecRunnerErrorsPassThrough(t *testing.T) {
	argv := []string{"wp", "x"}
	lost := &domain.ToolError{Kind: domain.KindConnectionLost, Message: "lost"}
	for _, e := range []error{lost, context.DeadlineExceeded, context.Canceled} {
		s := testSet(t, newFakeRunner(t).Fail(argv, e))
		_, err := s.run(context.Background(), Command{Argv: argv})
		require.Error(t, err)
		assert.True(t, errors.Is(err, e))
	}
}

func TestExecDefaults(t *testing.T) {
	argv := []string{"wp", "x"}
	r := newFakeRunner(t).Answer(argv, Output{})
	s := testSet(t, r)

	_, err := s.run(context.Background(), Command{Argv: argv})
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, r.Calls[0].Timeout)
	assert.Equal(t, int64(8<<20), r.Calls[0].MaxOutput)

	_, err = s.run(context.Background(), Command{Argv: argv, Timeout: time.Minute, MaxOutput: 10})
	require.NoError(t, err)
	assert.Equal(t, time.Minute, r.Calls[1].Timeout)
	assert.Equal(t, int64(10), r.Calls[1].MaxOutput)
}

func TestSiteFatalErrorCarriesThePHPMessage(t *testing.T) {
	argv := []string{"wp", "x"}
	s := testSet(t, newFakeRunner(t).
		Answer(argv, Output{ExitCode: 1, Stderr: "PHP Fatal error:  Uncaught Error: boom in /x.php:4"}))
	_, err := s.run(context.Background(), Command{Argv: argv})

	var fatal *siteFatalError
	require.ErrorAs(t, err, &fatal)
	assert.Equal(t, "Uncaught Error: boom in /x.php:4", fatal.PHP)
	assert.Equal(t, domain.KindSiteFatal, domain.KindOf(err))
	var te *domain.ToolError
	require.ErrorAs(t, err, &te)
	assert.Contains(t, err.Error(), "The site hit a PHP fatal error: Uncaught Error: boom in /x.php:4.")

	other := &domain.ToolError{Kind: domain.KindFailed, Message: "x"}
	assert.False(t, errors.As(other, &fatal))
}
