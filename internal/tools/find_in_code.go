package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/format"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

const (
	minSearchChars = 3
	maxSearchChars = 200
	// defaultCodeLimit and maxCodeLimit bound how many matches a result lists.
	defaultCodeLimit = 20
	maxCodeLimit     = 50
	// codeSearchTimeout and maxCodeOutput bound the grep command.
	codeSearchTimeout = 20 * time.Second
	maxCodeOutput     = 4 << 20

	noCodeMatches = "no matches in installed code"
)

// findInCode is the find_in_code tool.
type findInCode struct{ set *Set }

func (s *Set) findInCode() *findInCode { return &findInCode{set: s} }

type findInCodeParams struct {
	Text string `json:"text"`
	// Limit is a pointer to tell a missing limit from a zero one.
	Limit *int `json:"limit"`
}

func (*findInCode) Name() string { return "find_in_code" }

func (*findInCode) Description() string {
	return "Search the PHP files of the installed plugins, themes and mu-plugins for a fixed text, such as an option prefix " +
		"or a function name, to find out which code uses it. The text is plain, not a pattern. " +
		"The result lists where it was found: the plugin or theme, the file and the line number. " +
		"It never shows the code itself. No match means no installed code uses the text."
}

func (*findInCode) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "text": {
      "type": "string",
      "description": "The text to search for, from 3 to 200 characters, without line breaks. Matched exactly (case matters). Plain text, not a regular expression."
    },
    "limit": {
      "type": "integer",
      "description": "How many matches to list, from 1 to 50. Defaults to 20."
    }
  },
  "required": ["text"],
  "additionalProperties": false
}`)
}

func (*findInCode) Permission() domain.Permission { return domain.PermissionReadOnly }

// codeMatch is one place where the text was found.
type codeMatch struct {
	component string // "plugins/acme-forms"
	file      string // relative to the content directory
	line      int
}

// Execute implements agent.Tool.
func (t *findInCode) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	p, err := decodeParams[findInCodeParams](raw)
	if err != nil {
		return agent.Result{}, err
	}
	limit := defaultCodeLimit
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > maxCodeLimit {
		return agent.Result{}, invalidParams("parameter %q must be between 1 and %d", "limit", maxCodeLimit)
	}
	if n := utf8.RuneCountInString(p.Text); n < minSearchChars || n > maxSearchChars {
		return agent.Result{}, invalidParams("parameter %q must be from %d to %d characters", "text", minSearchChars, maxSearchChars)
	}
	if strings.ContainsAny(p.Text, "\n\r\x00") {
		return agent.Result{}, invalidParams("parameter %q must not contain line breaks or NUL", "text")
	}

	dir, err := t.set.contentDir(ctx)
	if err != nil {
		return agent.Result{}, withStep("find the content directory", err)
	}
	dir = path.Clean(dir)
	// The text is one argument after -e, so it is never read as an option.
	// -o keeps the source lines on the server, and the .php filter and the
	// limit are applied here because not every grep has --include.
	out, err := t.set.runProgram(ctx, Command{
		Argv: []string{
			"grep", "-rnoF", "-e", p.Text, "--",
			path.Join(dir, "plugins"), path.Join(dir, "themes"), path.Join(dir, "mu-plugins"),
		},
		Timeout:   codeSearchTimeout,
		MaxOutput: maxCodeOutput,
	})
	if err != nil {
		if tooMuchOutput(err) {
			return agent.Result{}, &domain.ToolError{
				Kind:    domain.KindFailed,
				Message: "The search found too many matches to read. Search for more specific text.",
			}
		}
		return agent.Result{}, err
	}

	unreadable := 0
	switch out.ExitCode {
	case 0:
	case 1:
		return agent.Result{Content: noCodeMatches + ".\n", Summary: noCodeMatches}, nil
	case 2:
		n, err := tolerableErrors(out)
		if err != nil {
			return agent.Result{}, err
		}
		unreadable = n
	default:
		return agent.Result{}, grepFailure(out)
	}
	if int64(len(out.Stdout)) > maxCodeOutput {
		return agent.Result{}, &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: "The search found too many matches to read. Search for more specific text.",
		}
	}

	matches, ignored := parseGrep(out.Stdout, dir, p.Text)
	return findResult(matches, ignored, unreadable, limit), nil
}

// tooMuchOutput reports whether the runner stopped the command for printing
// more than its limit.
func tooMuchOutput(err error) bool {
	var te *domain.ToolError
	return errors.As(err, &te) && te.Kind == domain.KindFailed && strings.Contains(te.Message, "output was larger than the limit")
}

// tolerableErrors checks the stderr of a grep that exited with 2. Paths that
// are missing (a site without mu-plugins) or can't be read leave the matches
// of the others valid, so it returns how many such paths there were. Any other
// error fails the tool.
func tolerableErrors(out Output) (int, error) {
	n := 0
	for _, line := range strings.Split(out.Stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasSuffix(line, "No such file or directory") && !strings.HasSuffix(line, "Permission denied") {
			return 0, grepFailure(out)
		}
		n++
	}
	if n == 0 {
		return 0, grepFailure(out)
	}
	return n, nil
}

// grepFailure is the failed tool of a grep that did not search.
func grepFailure(out Output) error {
	if line := format.FirstLine(out.Stderr); line != "" {
		return &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("grep exited with code %d: %s", out.ExitCode, sanitize.Cut(line, maxExcerpt)),
		}
	}
	return &domain.ToolError{
		Kind:    domain.KindFailed,
		Message: fmt.Sprintf("grep exited with code %d and printed no error.", out.ExitCode),
	}
}

// parseGrep reads "path:line:text" lines, where text is the searched text. The
// known ":"+text at the end comes off first and the line number is after the
// last colon left, so a path with colons parses. Lines that do not fit, such
// as notices about binary files, are counted in ignored. Only .php files in a
// component of the content directory are kept.
func parseGrep(stdout, dir, text string) (matches []codeMatch, ignored int) {
	prefix := dir + "/"
	for _, l := range strings.Split(stdout, "\n") {
		if l == "" {
			continue
		}
		rest, ok := strings.CutSuffix(l, ":"+text)
		if !ok {
			ignored++
			continue
		}
		i := strings.LastIndex(rest, ":")
		if i < 0 {
			ignored++
			continue
		}
		n, err := strconv.Atoi(rest[i+1:])
		file, underDir := strings.CutPrefix(rest[:i], prefix)
		if err != nil || n < 1 || !underDir {
			ignored++
			continue
		}
		parts := strings.Split(file, "/")
		if len(parts) < 2 || parts[1] == "" {
			ignored++
			continue
		}
		if !strings.HasSuffix(file, ".php") {
			continue
		}
		matches = append(matches, codeMatch{component: parts[0] + "/" + parts[1], file: file, line: n})
	}
	slices.SortFunc(matches, func(a, b codeMatch) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})
	return matches, ignored
}

// matchCount returns "1 match" or "3 matches".
func matchCount(n int) string {
	if n == 1 {
		return "1 match"
	}
	return fmt.Sprintf("%d matches", n)
}

// findResult describes the matches. It never includes the matched line.
func findResult(matches []codeMatch, ignored, unreadable, limit int) agent.Result {
	var b strings.Builder
	var summary string
	if len(matches) == 0 {
		b.WriteString(noCodeMatches + ".\n")
		summary = noCodeMatches
	} else {
		components := map[string]bool{}
		for _, m := range matches {
			components[m.component] = true
		}
		shown := matches[:min(len(matches), limit)]
		fmt.Fprintf(&b, "%s in %s.\n", matchCount(len(matches)), format.Count(len(components), "component"))
		for _, m := range shown {
			fmt.Fprintf(&b, "- %s: %s line %d\n", m.component, m.file, m.line)
		}
		if rest := len(matches) - len(shown); rest > 0 {
			fmt.Fprintf(&b, "%d more not listed because of the limit.\n", rest)
		}
		summary = matchCount(len(matches))
	}
	if unreadable > 0 {
		fmt.Fprintf(&b, "%s could not be read (missing or permission denied), so any code there was not searched.\n",
			format.Count(unreadable, "path"))
	}
	if ignored > 0 {
		fmt.Fprintf(&b, "%s of grep output did not fit the expected format and was ignored.\n", format.Count(ignored, "line"))
	}
	return agent.Result{Content: b.String(), Summary: summary}
}
