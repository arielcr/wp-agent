package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arielcr/wp-agent/internal/agent"
	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/sanitize"
)

const (
	// homeRequests is how many times the home page is requested. The last
	// response shows whether a cache works, and TTFB is the median.
	homeRequests = 3
	// maxHeaderBytes caps the header lines in a tool's content.
	maxHeaderBytes = 4000
	// maxHeaderValue caps one header value.
	maxHeaderValue = 1000
)

// reportedHeaders are the only response headers that reach the facts and the
// model: cache-related, security-related, Server, X-Powered-By and
// Content-Type. Never add Set-Cookie. Names are in canonical form.
var reportedHeaders = []string{
	// Cache.
	"Cache-Control", "Age", "Expires", "Etag", "Last-Modified", "Vary",
	"X-Cache", "X-Cache-Status", "X-Proxy-Cache", "X-Varnish", "Cf-Cache-Status", "X-Litespeed-Cache",
	// Security.
	"Strict-Transport-Security", "Content-Security-Policy", "X-Frame-Options",
	"X-Content-Type-Options", "Referrer-Policy", "Permissions-Policy",
	// Other.
	"Server", "X-Powered-By", "Content-Type",
}

// securityHeaders are the common security headers the content reports when
// they are missing. Strict-Transport-Security only counts on https.
var securityHeaders = []string{
	"Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy",
}

// httpCheck is the http_check tool.
type httpCheck struct{ set *Set }

func (s *Set) httpCheck() *httpCheck { return &httpCheck{set: s} }

type httpCheckParams struct {
	Path string `json:"path"`
}

func (*httpCheck) Name() string { return "http_check" }

func (*httpCheck) Description() string {
	return "Request a page of the site with HTTP GET and report its status, timing and selected response headers " +
		"(cache and security headers, Server, X-Powered-By, Content-Type). " +
		"The site's address is fixed: give only a path. Query strings, fragments and wp-cron.php are not allowed. " +
		"Without a path, or with \"/\", the home page is requested three times to measure the time to first byte " +
		"and to see whether a cache answers. Times are measured from the machine running wp-agent."
}

func (*httpCheck) Schema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {
      "type": "string",
      "description": "Path to request, starting with a single \"/\". Defaults to \"/\", the home page."
    }
  },
  "additionalProperties": false
}`)
}

func (*httpCheck) Permission() domain.Permission { return domain.PermissionReadOnly }

// Execute implements agent.Tool.
func (t *httpCheck) Execute(ctx context.Context, raw json.RawMessage) (agent.Result, error) {
	p, err := decodeParams[httpCheckParams](raw)
	if err != nil {
		return agent.Result{}, err
	}
	if p.Path == "" || p.Path == "/" {
		return t.home(ctx)
	}
	return t.page(ctx, p.Path)
}

// page requests one path. It produces content but no facts: only the home page
// does.
func (t *httpCheck) page(ctx context.Context, path string) (agent.Result, error) {
	res, err := t.set.env.Prober.Get(ctx, path)
	if err != nil {
		return agent.Result{}, err
	}
	var b strings.Builder
	writeResponse(&b, res, res.TTFB, "Time to first byte")
	if res.RefusedRedirect != "" {
		fmt.Fprintf(&b, "The page redirects to %s and the redirect was not followed: %s.\n", res.RefusedRedirect, res.RefusedReason)
	}
	b.WriteString(timingNote)
	return agent.Result{Content: b.String(), Summary: summarize(res)}, nil
}

// home requests the home page three times.
func (t *httpCheck) home(ctx context.Context) (agent.Result, error) {
	prober := t.set.env.Prober
	first, err := prober.Get(ctx, "/")
	if err != nil {
		var te *domain.ToolError
		if !errors.As(err, &te) {
			return agent.Result{}, err
		}
		return t.homeDown(domain.HomeResponseFacts{URL: t.set.siteURL(), Error: te.Message},
			"the home page request failed: "+te.Message,
			"The request to the home page failed: "+te.Message+"\n",
			"request failed: "+te.Message), nil
	}

	facts := domain.HomeResponseFacts{URL: first.URL, Status: first.Status, RefusedRedirect: first.RefusedRedirect, RefusedReason: first.RefusedReason}
	switch {
	case first.RefusedRedirect != "":
		return t.homeDown(facts,
			fmt.Sprintf("the home page redirects to %s and the redirect was not followed: %s", first.RefusedRedirect, first.RefusedReason),
			fmt.Sprintf("The home page answered %d and redirects to %s. The redirect was not followed: %s.\n%s",
				first.Status, first.RefusedRedirect, first.RefusedReason, timingNote),
			summarize(first)), nil
	case first.Status != http.StatusOK:
		reason := fmt.Sprintf("the home page answered %d", first.Status)
		var b strings.Builder
		writeResponse(&b, first, first.TTFB, "Time to first byte")
		b.WriteString(timingNote)
		return t.homeDown(facts, reason, b.String(), summarize(first)), nil
	}

	good := []Response{first}
	var notes []string
	for i := 2; i <= homeRequests; i++ {
		res, err := prober.Get(ctx, "/")
		var te *domain.ToolError
		switch {
		case errors.As(err, &te):
			notes = append(notes, fmt.Sprintf("Request %d failed: %s", i, te.Message))
		case err != nil:
			return agent.Result{}, err
		case res.RefusedRedirect != "":
			notes = append(notes, fmt.Sprintf("Request %d redirected to %s, which was not followed (%s), and was left out.",
				i, res.RefusedRedirect, res.RefusedReason))
		case res.Status != http.StatusOK:
			notes = append(notes, fmt.Sprintf("Request %d answered %d and was left out.", i, res.Status))
		default:
			good = append(good, res)
		}
	}

	ttfbs := make([]time.Duration, len(good))
	for i, r := range good {
		ttfbs[i] = r.TTFB
	}
	last := good[len(good)-1]
	page := domain.HomePageFacts{TTFB: median(ttfbs), Header: pickHeaders(last.Header)}

	var b strings.Builder
	label := fmt.Sprintf("Time to first byte (median of %d requests)", len(good))
	writeResponse(&b, last, page.TTFB, label)
	for _, n := range notes {
		b.WriteString(n + "\n")
	}
	if len(good) < homeRequests {
		fmt.Fprintf(&b, "The figures use %d of %d requests.\n", len(good), homeRequests)
	}
	b.WriteString(timingNote)

	summary := fmt.Sprintf("%d, first byte in %d ms", first.Status, page.TTFB.Milliseconds())
	return agent.Result{
		Content: b.String(),
		Summary: summary,
		Facts:   domain.Facts{HomeResponse: &facts, HomePage: &page},
	}, nil
}

// homeDown is the result when the home page can't be measured: the response
// facts are filled and the page facts are marked as not applicable. The tool
// itself succeeded: it found out that the site is down.
func (t *httpCheck) homeDown(resp domain.HomeResponseFacts, reason, content, summary string) agent.Result {
	return agent.Result{
		Content: content,
		Summary: summary,
		Facts: domain.Facts{
			HomeResponse: &resp,
			Missing:      []domain.MissingFact{{Kind: domain.FactHomePage, Failed: false, Reason: reason}},
		},
	}
}

const timingNote = "Times are measured from the machine running wp-agent, not from the server.\n"

// siteURL returns the configured address of the site, or "" if there is none.
func (s *Set) siteURL() string {
	if s.env.SiteURL == nil {
		return ""
	}
	return s.env.SiteURL.String()
}

func summarize(res Response) string {
	if res.RefusedRedirect != "" {
		return fmt.Sprintf("%d, redirect to %s refused", res.Status, res.RefusedRedirect)
	}
	return fmt.Sprintf("%d, first byte in %d ms", res.Status, res.TTFB.Milliseconds())
}

// writeResponse writes the plain-text description of a response.
func writeResponse(b *strings.Builder, res Response, ttfb time.Duration, ttfbLabel string) {
	fmt.Fprintf(b, "URL: %s\nStatus: %d\n%s: %d ms\nTotal time: %d ms\n",
		res.URL, res.Status, ttfbLabel, ttfb.Milliseconds(), res.Total.Milliseconds())

	header := pickHeaders(res.Header)
	var lines []string
	for _, name := range reportedHeaders {
		if vals := header.Values(name); len(vals) > 0 {
			lines = append(lines, "  "+name+": "+strings.Join(vals, ", "))
		}
	}
	if len(lines) > 0 {
		b.WriteString("Headers:\n" + sanitize.Limit(lines, maxHeaderBytes) + "\n")
	} else {
		b.WriteString("Headers: none of the reported ones were present.\n")
	}

	// A missing header on an error page says nothing about the site.
	var missing []string
	for _, name := range securityHeaders {
		if res.Status != http.StatusOK {
			break
		}
		if name == "Strict-Transport-Security" && !strings.HasPrefix(res.URL, "https://") {
			continue
		}
		if len(header.Values(name)) == 0 {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		b.WriteString("Missing security headers: " + strings.Join(missing, ", ") + "\n")
	}
}

// pickHeaders returns the reported headers of h, as a new Header.
func pickHeaders(h http.Header) http.Header {
	out := http.Header{}
	for _, name := range reportedHeaders {
		if vals := h.Values(name); len(vals) > 0 {
			out[name] = cutValues(vals)
		}
	}
	return out
}

// cutValues returns copies of header values cut at maxHeaderValue bytes.
func cutValues(vals []string) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = cutBytes(v, maxHeaderValue)
	}
	return out
}

// cutBytes shortens s to at most n bytes, ellipsis included, on a rune boundary.
func cutBytes(s string, n int) string {
	const ellipsis = "…"
	if len(s) <= n {
		return s
	}
	end := n - len(ellipsis)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + ellipsis
}

// median returns the middle value of ds, or the mean of the two middle ones.
// It does not change ds.
func median(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}
