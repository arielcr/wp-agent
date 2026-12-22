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
	// maxCodeSearches is how many searches one run may make. Each answer says
	// whether a text exists, so unlimited calls could rebuild a secret one
	// character at a time.
	maxCodeSearches = 20
	// maxNamedPaths is how many unreadable paths a result names.
	maxNamedPaths = 5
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
		"It never shows the code itself. Symlinked directories inside plugins and themes are not followed, " +
		"and paths that could not be read are named in the result, so no match means no match in the files it could read. " +
		"A binary file that contains the text is reported without a line number. At most 20 searches per run."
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
	line      int    // 0 for a binary file, where grep reports no line
}

// Execute implements agent.Tool.
func (t *findInCode) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	p, err := DecodeParams[findInCodeParams](raw)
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

	if t.set.codeSearches >= maxCodeSearches {
		return agent.Result{}, &domain.ToolError{
			Kind:    domain.KindDenied,
			Message: fmt.Sprintf("The limit of %d code searches for this run has been reached. Work with the results you have.", maxCodeSearches),
		}
	}
	t.set.codeSearches++

	dir, err := t.set.contentDir(ctx)
	if err != nil {
		return agent.Result{}, withStep("find the content directory", err)
	}
	dir = path.Clean(dir)
	prefix := strings.TrimSuffix(dir, "/") + "/"
	// The C locale keeps grep's messages in English, which are read below.
	// The text is one argument after -e, so it is never read as an option.
	// -o keeps the source lines on the server, and the .php filter and the
	// limit are applied here because not every grep has --include.
	out, err := t.set.runProgram(ctx, Command{
		Argv: []string{
			"env", "LC_ALL=C", "grep", "-rnoF", "-e", p.Text, "--",
			path.Join(dir, "plugins"), path.Join(dir, "themes"), path.Join(dir, "mu-plugins"),
		},
		Timeout:   codeSearchTimeout,
		MaxOutput: maxCodeOutput,
	})
	if err != nil {
		if errors.Is(err, domain.ErrOutputLimit) {
			return agent.Result{}, &domain.ToolError{
				Kind:    domain.KindFailed,
				Message: "The search found too many matches to read. Search for more specific text.",
			}
		}
		return agent.Result{}, err
	}

	notices, unreadable, noMUPlugins, err := readStderr(out, prefix)
	if err != nil {
		return agent.Result{}, err
	}
	switch out.ExitCode {
	case 0, 2:
	case 1:
		return findResult(nil, 0, unreadable, noMUPlugins, limit), nil
	default:
		return agent.Result{}, grepFailure(out)
	}
	if out.ExitCode == 2 && len(unreadable) == 0 && !noMUPlugins {
		return agent.Result{}, grepFailure(out)
	}
	if int64(len(out.Stdout)) > maxCodeOutput {
		return agent.Result{}, &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: "The search found too many matches to read. Search for more specific text.",
		}
	}

	matches, ignored := parseGrep(out.Stdout, prefix, p.Text)
	matches = append(matches, binaryMatches(slices.Concat(notices, stdoutNotices(out.Stdout)), prefix)...)
	return findResult(dedupe(matches), ignored, unreadable, noMUPlugins, limit), nil
}

// readStderr reads what grep printed on stderr. A path that is missing or
// can't be read leaves the matches of the others valid, so such paths are
// returned by name, relative to the content directory. A missing mu-plugins
// directory is not among them: most sites have none, so there was no code
// there to miss, and noMUPlugins reports it. A missing plugins or themes
// directory is, because it suggests that they were moved elsewhere. Notices
// about binary files come back as paths: GNU grep 3.5 and later prints them
// here, older versions on stdout, BusyBox not at all. They are not errors. Any
// other line fails the tool when grep exited with 2.
func readStderr(out Output, prefix string) (notices, unreadable []string, noMUPlugins bool, err error) {
	for _, line := range strings.Split(out.Stderr, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		body := strings.TrimPrefix(line, "grep: ")
		if p, ok := strings.CutSuffix(body, ": binary file matches"); ok {
			notices = append(notices, p)
			continue
		}
		if p, ok := strings.CutSuffix(body, ": No such file or directory"); ok && strings.TrimPrefix(p, prefix) == "mu-plugins" {
			noMUPlugins = true
			continue
		}
		matched := false
		for suffix, reason := range map[string]string{": No such file or directory": "missing", ": Permission denied": "permission denied"} {
			if p, ok := strings.CutSuffix(body, suffix); ok {
				unreadable = append(unreadable, fmt.Sprintf("%s (%s)", strings.TrimPrefix(p, prefix), reason))
				matched = true
				break
			}
		}
		if !matched && out.ExitCode == 2 {
			return nil, nil, false, grepFailure(out)
		}
	}
	return notices, unreadable, noMUPlugins, nil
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

// binaryNotice returns the file of the stdout line "Binary file X matches",
// which older GNU grep prints instead of the matches of a binary file.
func binaryNotice(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "Binary file ")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(rest, " matches")
}

func stdoutNotices(stdout string) []string {
	var files []string
	for _, l := range strings.Split(stdout, "\n") {
		if f, ok := binaryNotice(l); ok {
			files = append(files, f)
		}
	}
	return files
}

// binaryMatches turns the binary files that contain the text into matches
// without a line: a .php file with NUL bytes, such as an encoded plugin, is
// code that uses the text. Other binary files are left out.
func binaryMatches(files []string, prefix string) []codeMatch {
	var matches []codeMatch
	for _, f := range files {
		if m, ok := newMatch(f, 0, prefix); ok {
			matches = append(matches, m)
		}
	}
	return matches
}

// newMatch describes a match in a .php file under a component of the content
// directory.
func newMatch(path string, line int, prefix string) (codeMatch, bool) {
	file, ok := strings.CutPrefix(path, prefix)
	if !ok || !strings.HasSuffix(file, ".php") {
		return codeMatch{}, false
	}
	parts := strings.Split(file, "/")
	if len(parts) < 2 || parts[1] == "" {
		return codeMatch{}, false
	}
	return codeMatch{component: parts[0] + "/" + parts[1], file: file, line: line}, true
}

// dedupe sorts the matches and keeps one per file and line.
func dedupe(matches []codeMatch) []codeMatch {
	slices.SortFunc(matches, func(a, b codeMatch) int {
		return cmp.Or(strings.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})
	return slices.CompactFunc(matches, func(a, b codeMatch) bool { return a.file == b.file && a.line == b.line })
}

// parseGrep reads "path:line:text" lines, where text is the searched text. The
// known ":"+text at the end comes off first and the line number is after the
// last colon left, so a path with colons parses. Lines that do not fit are
// counted in ignored; the binary-file notices are not, they are read apart.
// Only .php files in a component of the content directory are kept. prefix is
// the content directory with a trailing slash.
func parseGrep(stdout, prefix, text string) (matches []codeMatch, ignored int) {
	for _, l := range strings.Split(stdout, "\n") {
		if l == "" {
			continue
		}
		if _, ok := binaryNotice(l); ok {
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
		if err != nil || n < 1 || !underDir || len(strings.Split(file, "/")) < 2 {
			ignored++
			continue
		}
		if m, ok := newMatch(rest[:i], n, prefix); ok {
			matches = append(matches, m)
		}
	}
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
func findResult(matches []codeMatch, ignored int, unreadable []string, noMUPlugins bool, limit int) agent.Result {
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
			where := fmt.Sprintf("line %d", m.line)
			if m.line == 0 {
				where = "line unknown (binary file)"
			}
			fmt.Fprintf(&b, "- %s: %s %s\n", m.component, m.file, where)
		}
		if rest := len(matches) - len(shown); rest > 0 {
			fmt.Fprintf(&b, "%d more not listed because of the limit.\n", rest)
		}
		summary = matchCount(len(matches))
	}
	if len(unreadable) > 0 {
		named := unreadable[:min(len(unreadable), maxNamedPaths)]
		list := strings.Join(named, ", ")
		if rest := len(unreadable) - len(named); rest > 0 {
			list += fmt.Sprintf(" and %d more", rest)
		}
		fmt.Fprintf(&b, "%s could not be read, so any code there was not searched: %s.\n", format.Count(len(unreadable), "path"), list)
	}
	if noMUPlugins {
		b.WriteString("The content directory has no mu-plugins directory.\n")
	}
	if ignored > 0 {
		fmt.Fprintf(&b, "%s of grep output did not fit the expected format and was ignored.\n", format.Count(ignored, "line"))
	}
	return agent.Result{Content: b.String(), Summary: summary}
}
