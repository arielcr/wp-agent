package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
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
	// logReadBytes is how much of the end of a log is read.
	logReadBytes = 2 << 20
	// defaultLogLimit and maxLogLimit bound how many groups a result lists.
	defaultLogLimit = 20
	maxLogLimit     = 50
	// maxContainsChars bounds the filter.
	maxContainsChars = 200
	// maxZones is how many unknown time zones a notice names.
	maxZones = 5

	// logTimeLayout is how a result writes a time. Times are UTC.
	logTimeLayout = "2006-01-02 15:04"
)

// readErrorLog is the read_error_log tool.
type readErrorLog struct{ set *Set }

func (s *Set) readErrorLog() *readErrorLog { return &readErrorLog{set: s} }

type errorLogParams struct {
	Contains string `json:"contains"`
	// Limit is a pointer to tell a missing limit from a zero one.
	Limit *int `json:"limit"`
}

func (*readErrorLog) Name() string { return "read_error_log" }

func (*readErrorLog) Description() string {
	return "Read the end of the site's PHP error log (at most the last 2 MB) and report its repeated errors as groups: " +
		"level, how many times, first and last seen (UTC) and the first line of the latest entry. " +
		"Numbers and IDs are ignored when grouping. The log is found automatically: the site's configured error log, " +
		"the path in WP_DEBUG_LOG, wp-content/debug.log, then php_errorlog and error_log in the WordPress directory. " +
		"Use contains to show only entries that include a text, such as a plugin's name: stack traces are searched too. " +
		"The filter changes what you read, not the audit's facts."
}

func (*readErrorLog) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "contains": {
      "type": "string",
      "description": "Only list entries that contain this text, matched without regard to case, stack trace included. Up to 200 characters. Plain text, not a regular expression."
    },
    "limit": {
      "type": "integer",
      "description": "How many groups to list, from 1 to 50. Defaults to 20."
    }
  },
  "additionalProperties": false
}`)
}

func (*readErrorLog) Permission() domain.Permission { return domain.PermissionReadOnly }

// Execute implements agent.Tool.
//
// Finding no log is not a failure: there is nothing to judge. A log that exists
// but can't be read is one, unless another log can be read. A lost connection
// or a cancelled context always comes back as an error.
func (t *readErrorLog) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	p, err := DecodeParams[errorLogParams](raw)
	if err != nil {
		return agent.Result{}, err
	}
	limit := defaultLogLimit
	if p.Limit != nil {
		limit = *p.Limit
	}
	if limit < 1 || limit > maxLogLimit {
		return agent.Result{}, invalidParams("parameter %q must be between 1 and %d", "limit", maxLogLimit)
	}
	if utf8.RuneCountInString(p.Contains) > maxContainsChars {
		return agent.Result{}, invalidParams("parameter %q must be at most %d characters", "contains", maxContainsChars)
	}

	cands, note, err := t.candidates(ctx)
	if err != nil {
		return agent.Result{}, err
	}
	found, err := t.find(ctx, cands)
	if err != nil {
		return agent.Result{}, err
	}
	switch {
	case found.path == "" && len(found.unreadable) > 0:
		first := found.unreadable[0]
		return agent.Result{}, &domain.ToolError{
			Kind:    domain.KindFailed,
			Message: fmt.Sprintf("The error log %s exists but could not be read: %s", first.path, first.reason),
		}
	case found.path == "":
		return noErrorLog(cands, note), nil
	}

	public, publicNotices, err := t.checkPublic(ctx, found.path)
	if err != nil {
		return agent.Result{}, err
	}
	parsed := parseLog(found.text, found.cut)
	entries := parsed.entries
	groups := groupEntries(entries)
	notices := slices.Concat(found.notices(), parsed.notices(found.path), publicNotices)
	if found.size > 0 && len(entries) == 0 {
		notices = append(notices, fmt.Sprintf("The error log %s has content, but no entries could be read from it.", found.path))
	}
	facts := domain.ErrorLogFacts{Path: found.path, Bytes: found.size, Public: public.public, URL: public.url, Groups: groups}

	view := logView{found: found, entries: len(entries), groups: groups, limit: limit, public: public, note: note}
	if p.Contains != "" {
		view.filter = p.Contains
		view.matched = filterEntries(entries, p.Contains)
	}
	return agent.Result{
		Content: view.content(),
		Summary: logSummary(found.size, len(entries), groups),
		Facts:   domain.Facts{ErrorLog: &facts, Notices: notices},
	}, nil
}

// noErrorLog is the result when no candidate exists: the log rules do not apply.
func noErrorLog(tried []string, note string) agent.Result {
	list := strings.Join(tried, ", ")
	content := "No error log was found. Paths tried: " + list + ".\n"
	if note != "" {
		content += note + "\n"
	}
	return agent.Result{
		Content: content,
		Summary: "no error log found",
		Facts: domain.Facts{Missing: []domain.MissingFact{{
			Kind: domain.FactErrorLog, Failed: false, Reason: "no error log found; tried " + list,
		}}},
	}
}

// candidates lists the places an error log can be, in the order they are tried.
// note is set when the default content directory had to be assumed.
func (t *readErrorLog) candidates(ctx context.Context) (paths []string, note string, err error) {
	s := t.set
	dir := path.Join(s.env.WP.Path, "wp-content")
	var configured string

	consts, cerr := s.constants(ctx)
	switch {
	case cerr == nil:
		if dir, err = s.contentDir(ctx); err != nil {
			return nil, "", err
		}
		_, configured = debugLog(consts)
	case endsRun(ctx, cerr):
		return nil, "", cerr
	default:
		note = "The wp-config.php constants could not be read (" + format.Clause(cerr.Error()) +
			"), so the default content directory is assumed."
	}

	for _, p := range []string{
		s.env.ErrorLog,
		configured,
		path.Join(dir, "debug.log"),
		path.Join(s.env.WP.Path, "php_errorlog"),
		path.Join(s.env.WP.Path, "error_log"),
	} {
		if p == "" {
			continue
		}
		// A relative path is relative to WordPress. It also can't be mistaken
		// for an option by the command that reads it.
		if !path.IsAbs(p) {
			p = path.Join(s.env.WP.Path, p)
		}
		if p = path.Clean(p); !slices.Contains(paths, p) {
			paths = append(paths, p)
		}
	}
	return paths, note, nil
}

// foundLog is what the search for a log found.
type foundLog struct {
	// path is "" when no log with content or empty log was found.
	path string
	size int64
	text string
	// read is how many bytes of the log text holds.
	read int
	// cut is true when the text is only the end of the log: the file is larger
	// than what was read, or it grew after its size was taken and the text
	// fills the window.
	cut bool
	// unreadable lists the logs that exist but could not be read.
	unreadable []unreadableLog
}

type unreadableLog struct{ path, reason string }

// notices says, for each log that exists but could not be read, that its
// errors are not in the report. They go to the report because the audit
// worked from another log.
func (f foundLog) notices() []string {
	var out []string
	for _, u := range f.unreadable {
		out = append(out, fmt.Sprintf("The error log %s exists but could not be read (%s), so its errors are not in this report.", u.path, format.Clause(u.reason)))
	}
	return out
}

// notices says which time zones of the log were not recognized. It names at
// most maxZones of them: a crafted log can have thousands.
func (p parsedLog) notices(logPath string) []string {
	zones := p.unknownZones
	if len(zones) == 0 {
		return nil
	}
	shown := zones[:min(len(zones), maxZones)]
	quoted := make([]string, len(shown))
	for i, z := range shown {
		quoted[i] = strconv.Quote(z)
	}
	list := strings.Join(quoted, ", ")
	if more := len(zones) - len(shown); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	what := "the time zone " + list + ", which is not recognized"
	if len(zones) > 1 {
		what = "the time zones " + list + ", which are not recognized"
	}
	return []string{fmt.Sprintf("The error log %s has times in %s: they are read as UTC.", logPath, what)}
}

var errLogMissing = errors.New("the file does not exist")

// find checks the candidates in order. The first log with content wins. Without
// one, the first empty log does.
func (t *readErrorLog) find(ctx context.Context, cands []string) (foundLog, error) {
	var found foundLog
	var empty string
	for _, p := range cands {
		size, err := t.size(ctx, p)
		if err == nil && size == 0 {
			if empty == "" {
				empty = p
			}
			continue
		}
		if err == nil {
			var text string
			if text, err = t.tail(ctx, p); err == nil {
				found.path, found.size, found.read = p, size, len(text)
				found.cut = size > int64(len(text)) || len(text) >= logReadBytes
				found.text = strings.ToValidUTF8(text, "\uFFFD")
				return found, nil
			}
		}
		switch {
		case errors.Is(err, errLogMissing):
		case endsRun(ctx, err):
			return foundLog{}, err
		default:
			found.unreadable = append(found.unreadable, unreadableLog{path: p, reason: err.Error()})
		}
	}
	if empty != "" {
		found.path = empty
	}
	return found, nil
}

// size returns the size of a file in bytes, or errLogMissing.
func (t *readErrorLog) size(ctx context.Context, p string) (int64, error) {
	out, err := t.set.runProgram(ctx, Command{Argv: logCommand("wc", "-c", p)})
	if err != nil {
		return 0, err
	}
	if out.ExitCode != 0 {
		return 0, readFailure("wc", out)
	}
	// The size is on the last line: what the account prints on login comes
	// first.
	fields := strings.Fields(format.LastLine(out.Stdout))
	if len(fields) == 0 {
		return 0, errors.New("wc printed unexpected output")
	}
	n, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("wc printed unexpected output")
	}
	return n, nil
}

// tail returns the end of a file.
func (t *readErrorLog) tail(ctx context.Context, p string) (string, error) {
	out, err := t.set.runProgram(ctx, Command{Argv: logCommand("tail", "-c", strconv.Itoa(logReadBytes), p)})
	if err != nil {
		return "", err
	}
	if out.ExitCode != 0 {
		return "", readFailure("tail", out)
	}
	return out.Stdout, nil
}

// logCommand returns a command that runs in the C locale. ssh can pass the
// user's language to the server, which would translate the error messages that
// are read below.
func logCommand(program string, args ...string) []string {
	return append([]string{"env", "LC_ALL=C", program}, args...)
}

// readFailure explains a non-zero exit of wc or tail. A file that does not
// exist is errLogMissing.
func readFailure(program string, out Output) error {
	if strings.Contains(out.Stderr, "No such file or directory") || strings.Contains(out.Stderr, "Not a directory") {
		return errLogMissing
	}
	if line := format.FirstLine(out.Stderr); line != "" {
		return errors.New(sanitize.Cut(line, maxExcerpt))
	}
	return fmt.Errorf("%s exited with code %d and printed no error", program, out.ExitCode)
}

// publicness is whether the log can be fetched over HTTP.
type publicness struct {
	public bool
	// checked is false when the log is outside the WordPress directory, so no
	// request was sent, or the request failed.
	checked bool
	// urlPath is the path that was requested, relative to the site's address.
	// It is set only when checked is.
	urlPath string
	// url is the address the site answered at, set only when public is. For
	// a site in a subdirectory it includes the site's path.
	url string
}

// checkPublic asks the site for a log under the WordPress directory. It is
// public when the site answers 200 at the requested address itself, not after
// a redirect, with something other than an HTML page: many sites answer a
// missing file with a normal page. A request that fails is a notice.
func (t *readErrorLog) checkPublic(ctx context.Context, logPath string) (publicness, []string, error) {
	root := path.Clean(t.set.env.WP.Path)
	rel, ok := strings.CutPrefix(logPath, strings.TrimSuffix(root, "/")+"/")
	if !ok {
		return publicness{}, nil, nil
	}
	notice := func(why string) (publicness, []string, error) {
		return publicness{}, []string{fmt.Sprintf(
			"Whether the error log %s is publicly readable could not be checked: %s.", logPath, format.Clause(why))}, nil
	}
	if t.set.env.Prober == nil {
		return notice("no HTTP client is available")
	}
	want := (&url.URL{Path: "/" + rel}).EscapedPath()
	res, err := t.set.env.Prober.Get(ctx, want)
	if err != nil {
		if endsRun(ctx, err) {
			return publicness{}, nil, err
		}
		return notice(err.Error())
	}
	final, err := url.Parse(res.URL)
	atWant := err == nil && strings.HasSuffix(final.EscapedPath(), want)
	public := res.Status == 200 && res.RefusedRedirect == "" && atWant && !isHTML(res.Header.Get("Content-Type"))
	p := publicness{public: public, checked: true, urlPath: want}
	if public {
		p.url = res.URL
	}
	return p, nil, nil
}

// isHTML reports whether a Content-Type header names an HTML page.
func isHTML(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		media, _, _ = strings.Cut(strings.ToLower(contentType), ";")
	}
	media = strings.TrimSpace(media)
	return media == "text/html" || media == "application/xhtml+xml"
}

// filterEntries returns the entries that contain text, without regard to case.
// The whole entry is searched, stack trace included.
func filterEntries(entries []logEntry, text string) []logEntry {
	needle := strings.ToLower(text)
	var out []logEntry
	for _, e := range entries {
		if strings.Contains(strings.ToLower(e.text), needle) {
			out = append(out, e)
		}
	}
	return out
}

// logView is what a result's content describes.
type logView struct {
	found   foundLog
	entries int
	groups  []domain.LogGroup
	limit   int
	public  publicness
	note    string
	// filter is the text of the filter, or "". matched are the entries that
	// contain it.
	filter  string
	matched []logEntry
}

func (v logView) content() string {
	var b strings.Builder
	f := v.found
	fmt.Fprintf(&b, "Log: %s\n", f.path)
	if f.cut {
		fmt.Fprintf(&b, "Size: %s (read the last %s; older entries are not covered)\n", format.Bytes(f.size), format.Bytes(int64(f.read)))
	} else {
		fmt.Fprintf(&b, "Size: %s (read all of it)\n", format.Bytes(f.size))
	}
	switch {
	case v.public.public:
		b.WriteString("Publicly readable over HTTP: yes\n")
	case v.public.checked:
		fmt.Fprintf(&b, "Publicly readable over HTTP: no (not at %s)\n", v.public.urlPath)
	default:
		b.WriteString("Publicly readable over HTTP: no (not requested or could not be checked)\n")
	}
	for _, u := range f.unreadable {
		fmt.Fprintf(&b, "Could not read %s: %s\n", u.path, u.reason)
	}
	if v.note != "" {
		b.WriteString(v.note + "\n")
	}
	if f.size == 0 {
		b.WriteString("The log is empty.\n")
		return b.String()
	}
	if v.entries == 0 {
		b.WriteString("No entries could be read from the log.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "%s in %s. Times are UTC.\n", format.Count(v.entries, "entry"), format.Count(len(v.groups), "group"))

	groups := v.groups
	if v.filter != "" {
		groups = groupEntries(v.matched)
		switch len(v.matched) {
		case 0:
			fmt.Fprintf(&b, "The filter %q matched no entries.\n", v.filter)
		default:
			fmt.Fprintf(&b, "The filter %q matched %s in %s.\n", v.filter, format.Count(len(v.matched), "entry"), format.Count(len(groups), "group"))
		}
	}
	if len(groups) == 0 {
		return b.String()
	}

	shown := groups[:min(len(groups), v.limit)]
	lines := make([]string, len(shown))
	for i, g := range shown {
		lines[i] = groupLine(g)
	}
	listed := sanitize.Limit(lines, maxListBytes)
	b.WriteString(listed + "\n")

	cutByBytes := listed != strings.Join(lines, "\n")
	switch {
	case cutByBytes:
		fmt.Fprintf(&b, "%d groups match. Use `contains` or `limit` to narrow them.\n", len(groups))
	case len(groups) > len(shown):
		fmt.Fprintf(&b, "Showing %d of %d groups. Use `contains` or `limit` to narrow them.\n", len(shown), len(groups))
	}
	return b.String()
}

// groupLine describes a group on one line.
func groupLine(g domain.LogGroup) string {
	times := "no timestamp"
	if !g.LastSeen.IsZero() {
		times = "first " + g.FirstSeen.UTC().Format(logTimeLayout) + ", last " + g.LastSeen.UTC().Format(logTimeLayout)
	}
	n := fmt.Sprintf("%d times", g.Count)
	if g.Count == 1 {
		n = "1 time"
	}
	return fmt.Sprintf("- %s, %s, %s: %s", g.Level, n, times, sanitize.Cut(g.Message, maxExcerpt))
}

// logSummary is the one-line summary, such as
// "31 entries in 3 groups, last fatal 2026-12-19".
func logSummary(size int64, entries int, groups []domain.LogGroup) string {
	switch {
	case size == 0:
		return "empty log"
	case entries == 0:
		return "no entries could be read"
	}
	var fatal bool
	var last time.Time
	for _, g := range groups {
		if g.Level == levelFatal {
			fatal = true
			if g.LastSeen.After(last) {
				last = g.LastSeen
			}
		}
	}
	tail := "no fatal errors"
	switch {
	case fatal && last.IsZero():
		tail = "fatal errors without a date"
	case fatal:
		tail = "last fatal " + last.UTC().Format(time.DateOnly)
	}
	return fmt.Sprintf("%s in %s, %s", format.Count(entries, "entry"), format.Count(len(groups), "group"), tail)
}
