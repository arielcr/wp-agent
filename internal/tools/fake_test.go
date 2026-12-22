package tools

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeRunner answers commands from a table keyed by the full argument list.
// It records every command it runs and fails the test on an unexpected one.
type fakeRunner struct {
	t       *testing.T
	answers map[string]fakeAnswer
	// Calls lists the commands run, in order.
	Calls []Command
}

type fakeAnswer struct {
	out Output
	err error
}

func newFakeRunner(t *testing.T) *fakeRunner {
	t.Helper()
	return &fakeRunner{t: t, answers: map[string]fakeAnswer{}}
}

// wpRunner is a fakeRunner that answers "wp cli info", which every command
// that loads WordPress needs first, with the output of WP-CLI 3.0.
func wpRunner(t *testing.T) *fakeRunner {
	t.Helper()
	return newFakeRunner(t).Answer(cliInfoArgv, Output{Stdout: fixture(t, "3.0", "cli_info.json")})
}

func fakeKey(argv []string) string { return strings.Join(argv, "\x00") }

// Answer makes the runner reply with out whenever argv is run.
func (f *fakeRunner) Answer(argv []string, out Output) *fakeRunner {
	f.answers[fakeKey(argv)] = fakeAnswer{out: out}
	return f
}

// Fail makes the runner return err whenever argv is run.
func (f *fakeRunner) Fail(argv []string, err error) *fakeRunner {
	f.answers[fakeKey(argv)] = fakeAnswer{err: err}
	return f
}

// Count returns how many times argv was run.
func (f *fakeRunner) Count(argv []string) int {
	n := 0
	for _, c := range f.Calls {
		if fakeKey(c.Argv) == fakeKey(argv) {
			n++
		}
	}
	return n
}

// Run implements Runner.
func (f *fakeRunner) Run(_ context.Context, c Command) (Output, error) {
	f.t.Helper()
	f.Calls = append(f.Calls, c)
	a, ok := f.answers[fakeKey(c.Argv)]
	if !ok {
		f.t.Errorf("unexpected command: %q", c.Argv)
		return Output{}, &unexpectedCommandError{argv: c.Argv}
	}
	return a.out, a.err
}

type unexpectedCommandError struct{ argv []string }

func (e *unexpectedCommandError) Error() string {
	return "unexpected command: " + strings.Join(e.argv, " ")
}

// loginBanner is text that some accounts print on every login, before any
// command's output.
const loginBanner = "Welcome to acme hosting\nToday's tip: back up often.\n\n"

// fixture returns testdata/wpcli-<version>/<name>.
func fixture(t *testing.T, version, name string) string {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("testdata"), path.Join("wpcli-"+version, name))
	require.NoError(t, err)
	return string(b)
}

// wpVersions are the WP-CLI versions the fixtures were captured with.
var wpVersions = []string{"3.0", "2.12", "2.10"}

// errorFixture loads an error_*.txt fixture into an Output. The file has the
// sections "--- stdout ---", "--- stderr ---" and "--- exit code ---".
func errorFixture(t *testing.T, version, name string) Output {
	t.Helper()
	var out Output
	var section string
	var stdout, stderr, code []string
	for _, line := range strings.Split(fixture(t, version, name), "\n") {
		switch line {
		case "--- stdout ---", "--- stderr ---", "--- exit code ---":
			section = line
			continue
		}
		switch section {
		case "--- stdout ---":
			stdout = append(stdout, line)
		case "--- stderr ---":
			stderr = append(stderr, line)
		case "--- exit code ---":
			code = append(code, line)
		}
	}
	out.Stdout = strings.Join(stdout, "\n")
	out.Stderr = strings.Join(stderr, "\n")
	n, err := strconv.Atoi(strings.TrimSpace(strings.Join(code, "")))
	require.NoError(t, err)
	out.ExitCode = n
	return out
}

// fakeProber answers requests from a script: for each path, the steps are
// used in order. It fails the test on a request it has no step for.
type fakeProber struct {
	t     *testing.T
	steps map[string][]probeStep
	// Calls lists the paths requested, in order.
	Calls []string
}

type probeStep struct {
	res Response
	err error
}

func newFakeProber(t *testing.T) *fakeProber {
	t.Helper()
	return &fakeProber{t: t, steps: map[string][]probeStep{}}
}

// Then adds the next answer for path.
func (f *fakeProber) Then(path string, res Response, err error) *fakeProber {
	f.steps[path] = append(f.steps[path], probeStep{res: res, err: err})
	return f
}

// Get implements Prober.
func (f *fakeProber) Get(_ context.Context, path string) (Response, error) {
	f.t.Helper()
	f.Calls = append(f.Calls, path)
	steps := f.steps[path]
	if len(steps) == 0 {
		f.t.Errorf("unexpected request for %q", path)
		return Response{}, errors.New("unexpected request")
	}
	f.steps[path] = steps[1:]
	return steps[0].res, steps[0].err
}
