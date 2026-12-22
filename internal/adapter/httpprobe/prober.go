// Package httpprobe sends the HTTP requests of the http_check tool. The host
// always comes from the site's configuration: callers supply only a path, and
// every URL, redirects included, is checked against that host.
package httpprobe

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/arielcr/wp-agent/internal/domain"
	"github.com/arielcr/wp-agent/internal/tools"
)

const (
	// requestTimeout bounds one Get, redirects included.
	requestTimeout = 10 * time.Second
	// maxRedirects is how many redirects one Get follows.
	maxRedirects = 5
	// maxBody is how much of a response body is read before it is dropped.
	maxBody = 1 << 20
	// maxPathBytes is the longest path the model may ask for.
	maxPathBytes = 2000
)

// BasicAuth is the HTTP basic authentication of a protected site.
type BasicAuth struct {
	Username, Password string
}

// Prober sends GET requests to one site. It keeps no cookies. A Prober is
// safe for use by one goroutine at a time.
type Prober struct {
	base      *url.URL
	auth      *BasicAuth
	userAgent string
	timeout   time.Duration
	client    *http.Client
}

// A Prober is what the tools use to reach the site.
var _ tools.Prober = (*Prober)(nil)

// New returns a Prober for the site at base. auth may be nil.
//
// Requests use the proxy from the environment (HTTP_PROXY, HTTPS_PROXY and
// NO_PROXY), like any Go program. That is the user's own network setup, not
// something the model can change.
func New(base *url.URL, auth *BasicAuth, userAgent string) *Prober {
	return &Prober{
		base:      base,
		auth:      auth,
		userAgent: userAgent,
		timeout:   requestTimeout,
		client: &http.Client{
			Transport: http.DefaultTransport.(*http.Transport).Clone(),
			// Redirects are followed by Get, which checks every one.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Get requests a path of the site. Redirects to the same host are followed. A
// redirect that leaves the site is not followed: Response.RefusedRedirect says
// where it goes and Response.RefusedReason why it was refused. A network or
// TLS failure is a *domain.ToolError. A cancelled context is returned wrapped,
// not as a ToolError.
func (p *Prober) Get(ctx context.Context, path string) (tools.Response, error) {
	u, err := p.resolve(path)
	if err != nil {
		return tools.Response{}, err
	}
	start := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	for hops := 0; ; hops++ {
		res, err := p.fetch(reqCtx, u)
		if err != nil {
			return tools.Response{}, p.failure(ctx, u, err)
		}
		res.Total = time.Since(start)

		target, ok := redirectTarget(res, u)
		if !ok {
			return res, nil
		}
		if reason := p.refusal(u, target); reason != "" {
			res.RefusedRedirect = publicURL(target)
			res.RefusedReason = reason
			return res, nil
		}
		if hops == maxRedirects {
			return tools.Response{}, &domain.ToolError{
				Kind:    domain.KindFailed,
				Message: fmt.Sprintf("The site redirected more than %d times.", maxRedirects),
			}
		}
		u = target
	}
}

// fetch sends one request and reads the body, up to maxBody, to measure it.
func (p *Prober) fetch(ctx context.Context, u *url.URL) (tools.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return tools.Response{}, err
	}
	req.Header.Set("User-Agent", p.userAgent)
	authenticated := p.auth != nil && p.sendsCredentials(u)
	if authenticated {
		req.SetBasicAuth(p.auth.Username, p.auth.Password)
	}

	var t timer
	resp, err := p.client.Do(req.WithContext(httptrace.WithClientTrace(ctx, t.trace())))
	if err != nil {
		return tools.Response{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody)); err != nil {
		return tools.Response{}, err
	}
	return tools.Response{
		URL:    u.String(),
		Status: resp.StatusCode,
		TTFB:   t.ttfb(),
		Header: resp.Header,

		Authenticated: authenticated,
	}, nil
}

// timer measures the time from the moment the request was written to the first
// byte of the response. Connection setup is not part of it. The trace hooks
// run on other goroutines than the caller's.
type timer struct {
	mu            sync.Mutex
	wrote, gotOne time.Time
}

func (t *timer) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		WroteRequest: func(httptrace.WroteRequestInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.wrote = time.Now()
		},
		GotFirstResponseByte: func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.gotOne = time.Now()
		},
	}
}

func (t *timer) ttfb() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.wrote.IsZero() || t.gotOne.Before(t.wrote) {
		return 0
	}
	return t.gotOne.Sub(t.wrote)
}

// redirectTarget returns where a response sends the client, if it does.
func redirectTarget(res tools.Response, from *url.URL) (*url.URL, bool) {
	switch res.Status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, false
	}
	loc := res.Header.Get("Location")
	if loc == "" {
		return nil, false
	}
	target, err := from.Parse(loc)
	if err != nil {
		return nil, false
	}
	return target, true
}

// Reasons a redirect is not followed.
const (
	reasonHost        = "it goes to another host"
	reasonPort        = "it goes to another port"
	reasonDowngrade   = "it goes from https to http"
	reasonCredentials = "the URL contains credentials"
	reasonPath        = "it leaves the site's path"
	reasonCron        = "it runs wp-cron.php"
)

// refusal explains why a redirect from one URL to another is not followed, or
// returns "" when it is. A redirect stays on the site: same host and port as
// the base URL, never from https to http, under the base path and never to
// wp-cron.php. An upgrade from http to https on the default ports counts as
// the same host. The site may add a query string to the target.
func (p *Prober) refusal(from, to *url.URL) string {
	switch {
	case to.User != nil:
		return reasonCredentials
	case (to.Scheme != "http" && to.Scheme != "https") || !strings.EqualFold(to.Hostname(), p.base.Hostname()):
		return reasonHost
	case from.Scheme == "https" && to.Scheme == "http":
		return reasonDowngrade
	case !p.samePort(to):
		return reasonPort
	}
	if err := checkSegments(to.EscapedPath()); err != nil {
		if errors.Is(err, errCron) {
			return reasonCron
		}
		return reasonPath
	}
	if base := strings.TrimRight(p.base.EscapedPath(), "/"); to.EscapedPath() != base && !strings.HasPrefix(to.EscapedPath(), base+"/") {
		return reasonPath
	}
	return ""
}

// samePort reports whether u is on the base's port, or is the https upgrade of
// a base on the default http port.
func (p *Prober) samePort(u *url.URL) bool {
	if effectivePort(u) == effectivePort(p.base) {
		return true
	}
	return p.base.Scheme == "http" && effectivePort(p.base) == "80" &&
		u.Scheme == "https" && effectivePort(u) == "443"
}

// publicURL is u without credentials, query and fragment: what the model may see.
func publicURL(u *url.URL) string {
	c := *u
	c.User, c.RawQuery, c.Fragment, c.RawFragment, c.ForceQuery = nil, "", "", "", false
	return c.String()
}

var (
	errCron    = errors.New("wp-cron.php")
	errSegment = errors.New("bad segment")
)

// checkSegments rejects an escaped path with a wp-cron.php segment, a "." or
// ".." segment, or a segment that hides a slash, a backslash or a control
// character behind percent-encoding. Each segment is decoded, cut at ";" and
// stripped of trailing dots and spaces before it is compared, because some
// servers ignore those. It returns errCron or errSegment.
func checkSegments(escaped string) error {
	for seg := range strings.SplitSeq(escaped, "/") {
		dec, err := url.PathUnescape(seg)
		if err != nil {
			return errSegment
		}
		name, _, _ := strings.Cut(dec, ";")
		name = strings.TrimRight(name, ". ")
		switch {
		case strings.EqualFold(name, "wp-cron.php"):
			return errCron
		case dec == "." || dec == "..", strings.ContainsAny(dec, `/\`),
			strings.ContainsFunc(dec, func(r rune) bool { return r < 0x20 || r == 0x7f }):
			return errSegment
		}
	}
	return nil
}

// sendsCredentials reports whether basic authentication may go to u: only to
// the base host, over the base's scheme or https.
func (p *Prober) sendsCredentials(u *url.URL) bool {
	return strings.EqualFold(u.Hostname(), p.base.Hostname()) &&
		(u.Scheme == p.base.Scheme || u.Scheme == "https")
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// resolve turns a path into a URL on the base site. The path must start with
// one "/" and may not hold a query string, a fragment, backslashes, control
// characters, "." or ".." segments or wp-cron.php, in any letter case and
// percent-encoded or not. The result is parsed again and must still have the
// base's scheme, host and port, and a path under the base path.
func (p *Prober) resolve(reqPath string) (*url.URL, error) {
	const allowed = `The path must start with a single "/" and may not contain a query string, a fragment, backslashes, control characters, "." or ".." segments or wp-cron.php.`
	reject := func(why string) error {
		return &domain.ToolError{Kind: domain.KindInvalidParams, Message: fmt.Sprintf("Invalid path: %s. %s", why, allowed)}
	}

	if !strings.HasPrefix(reqPath, "/") || strings.HasPrefix(reqPath, "//") {
		return nil, reject("it does not start with a single /")
	}
	if strings.ContainsAny(reqPath, `?#\`) {
		return nil, reject("it contains a query string, a fragment or a backslash")
	}
	for _, r := range reqPath {
		if r < 0x20 || r == 0x7f {
			return nil, reject("it contains a control character")
		}
	}
	if len(reqPath) > maxPathBytes {
		return nil, reject(fmt.Sprintf("it is longer than %d bytes", maxPathBytes))
	}
	switch err := checkSegments(reqPath); {
	case errors.Is(err, errCron):
		return nil, reject("wp-cron.php is not allowed, because requesting it runs scheduled jobs")
	case err != nil:
		return nil, reject(`it has an invalid percent-encoding, a "." or ".." segment, or an encoded slash, backslash or control character`)
	}

	basePath := strings.TrimRight(p.base.EscapedPath(), "/")
	u, err := url.Parse(p.base.Scheme + "://" + p.base.Host + basePath + reqPath)
	if err != nil {
		return nil, reject("it is not a valid URL path")
	}
	if u.Scheme != p.base.Scheme || u.Host != p.base.Host || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, reject("it leaves the site")
	}
	if want := strings.TrimRight(p.base.Path, "/"); u.Path != want && !strings.HasPrefix(u.Path, want+"/") {
		return nil, reject("it leaves the site's path")
	}
	return u, nil
}

// failure turns a request error into what the tool reports.
func (p *Prober) failure(ctx context.Context, u *url.URL, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("request to %s: %w", u, ctx.Err())
	}
	fail := func(kind domain.ErrorKind, format string, args ...any) error {
		return &domain.ToolError{Kind: kind, Message: fmt.Sprintf(format, args...)}
	}

	var (
		hostErr x509.HostnameError
		authErr x509.UnknownAuthorityError
		certErr x509.CertificateInvalidError
		dnsErr  *net.DNSError
		netErr  net.Error
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
		return fail(domain.KindTimeout, "The site did not answer within %s.", p.timeout)
	case errors.As(err, &hostErr):
		return fail(domain.KindFailed, "The site's certificate isn't valid for the host %s.", u.Hostname())
	case errors.As(err, &authErr):
		return fail(domain.KindFailed, "The site's certificate is not signed by a trusted authority.")
	case errors.As(err, &certErr):
		return fail(domain.KindFailed, "The site's certificate is not valid, for example expired.")
	case errors.As(err, &dnsErr):
		return fail(domain.KindFailed, "The host %s could not be found.", u.Hostname())
	case errors.Is(err, syscall.ECONNREFUSED):
		return fail(domain.KindFailed, "The connection to %s was refused.", u.Host)
	}
	return &domain.ToolError{Kind: domain.KindFailed, Message: "The request to the site failed.", Err: err}
}
