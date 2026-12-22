package httpprobe

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

func TestResolve(t *testing.T) {
	tests := []struct {
		base, path, want string
	}{
		{"https://example.com", "/about/", "https://example.com/about/"},
		{"https://example.com/", "/about/", "https://example.com/about/"},
		{"https://example.com/blog", "/about/", "https://example.com/blog/about/"},
		{"https://example.com/blog/", "/", "https://example.com/blog/"},
		{"https://example.com", "/", "https://example.com/"},
		{"https://example.com:8443", "/a", "https://example.com:8443/a"},
		{"https://example.com", "/caf\u00e9/", "https://example.com/caf%C3%A9/"},
		{"https://example.com", "/a%20b", "https://example.com/a%20b"},
		{"https://example.com", "/%252e%252e/x", "https://example.com/%252e%252e/x"},
		{"https://example.com", "/" + strings.Repeat("a", 1999), "https://example.com/" + strings.Repeat("a", 1999)},
	}
	for _, tt := range tests {
		t.Run(tt.base+tt.path, func(t *testing.T) {
			p := New(mustParse(t, tt.base), nil, "ua")
			u, err := p.resolve(tt.path)
			require.NoError(t, err)
			assert.Equal(t, tt.want, u.String())
		})
	}
}

func TestResolveRejects(t *testing.T) {
	paths := []string{
		"", "//evil.example/x", "about", "https://evil.example/", `/\evil.example`, `/a\b`,
		"/a?b=1", "/a#b", "/../x", "/a/..", "/./x", "/%2e%2e/x", "/%2E/x", "/a/%2e%2E/b",
		"/wp-cron.php", "/WP-Cron.php", "/wp-cron.php.", "/wp-cron.php%20", "/wp-cron.php;x", "/wp-cron.php. .", "/%57p-cron.php",
		"/" + strings.Repeat("a", 2001), "/a/wp-cron.php/b", "/wp%2dcron.php", "/wp-cron%2Ephp",
		"/a%2fb", "/a%5cb", "/a%00b", "/a\x00b", "/a\nb", "/a\tb", "/a\x7fb", "/%zz",
	}
	// /wp%2dcron.php is a different segment for the server only if the server
	// does not decode it; we decode, so it must be rejected.
	for _, base := range []string{"https://example.com", "https://example.com/blog"} {
		p := New(mustParse(t, base), nil, "ua")
		for _, path := range paths {
			t.Run(base+" "+path, func(t *testing.T) {
				u, err := p.resolve(path)
				require.Error(t, err, "resolved to %v", u)
				assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
				assert.Contains(t, err.Error(), "path")
			})
		}
	}
}

func TestGetSendsUserAgentAndAuthAndKeepsNoCookies(t *testing.T) {
	var mu sync.Mutex
	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r)
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "secret", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/next", http.StatusFound)
			return
		}
		w.Header().Set("X-Test", "1")
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()

	p := New(mustParse(t, srv.URL), &BasicAuth{Username: "user", Password: "pass"}, "wp-agent-test")
	res, err := p.Get(context.Background(), "/start")
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/next", res.URL)
	assert.Equal(t, 200, res.Status)
	assert.Empty(t, res.RefusedRedirect)
	assert.Equal(t, "1", res.Header.Get("X-Test"))
	assert.GreaterOrEqual(t, res.Total, res.TTFB)

	_, err = p.Get(context.Background(), "/again")
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 3)
	for _, r := range seen {
		u, pw, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "user", u)
		assert.Equal(t, "pass", pw)
		assert.Equal(t, "wp-agent-test", r.UserAgent())
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Equal(t, http.MethodGet, r.Method)
	}
}

func TestGetTTFBStartsAfterTheRequestIsWritten(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(60 * time.Millisecond)
		_, _ = w.Write([]byte("x"))
	}))
	defer srv.Close()
	res, err := New(mustParse(t, srv.URL), nil, "ua").Get(context.Background(), "/")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.TTFB, 50*time.Millisecond)
	assert.GreaterOrEqual(t, res.Total, res.TTFB)
}

func TestGetFollowsAtMostFiveRedirects(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/loop", http.StatusMovedPermanently)
	}))
	defer srv.Close()
	_, err := New(mustParse(t, srv.URL), nil, "ua").Get(context.Background(), "/loop")
	require.Error(t, err)
	assert.Equal(t, domain.KindFailed, domain.KindOf(err))
	assert.Contains(t, err.Error(), "redirect")
	assert.EqualValues(t, 6, hits.Load(), "the first request plus five redirects")
}

func TestGetFiveRedirectsStillWork(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1":
			http.Redirect(w, r, "/2", http.StatusFound)
		case "/2":
			http.Redirect(w, r, "/3", http.StatusFound)
		case "/3":
			http.Redirect(w, r, "/4", http.StatusFound)
		case "/4":
			http.Redirect(w, r, "/5", http.StatusFound)
		case "/5":
			http.Redirect(w, r, "/done", http.StatusFound)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()
	res, err := New(mustParse(t, srv.URL), nil, "ua").Get(context.Background(), "/1")
	require.NoError(t, err)
	assert.Equal(t, 200, res.Status)
}

func TestGetStopsAtRedirectToAnotherHost(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		otherHits.Add(1)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x?token=abc#frag", http.StatusFound)
	}))
	defer srv.Close()

	p := New(mustParse(t, srv.URL), &BasicAuth{Username: "u", Password: "p"}, "ua")
	res, err := p.Get(context.Background(), "/")
	require.NoError(t, err)
	assert.Equal(t, http.StatusFound, res.Status)
	assert.Equal(t, other.URL+"/x", res.RefusedRedirect, "no query or fragment")
	assert.Equal(t, "it goes to another port", res.RefusedReason)
	assert.Equal(t, srv.URL+"/", res.URL)
	assert.Zero(t, otherHits.Load())
}

func TestGetRefusesRedirectsThatBreakTheSiteRules(t *testing.T) {
	tests := []struct {
		name, base, location, wantRedirect, wantReason string
	}{
		{"wp-cron", "", "/wp-cron.php", "/wp-cron.php", "it runs wp-cron.php"},
		{"wp-cron with a query", "", "/wp-cron.php?doing_wp_cron", "/wp-cron.php", "it runs wp-cron.php"},
		{"wp-cron encoded", "", "/%57p-cron.php", "/%57p-cron.php", "it runs wp-cron.php"},
		{"wp-cron in a subdirectory", "", "/a/WP-CRON.php/b", "/a/WP-CRON.php/b", "it runs wp-cron.php"},
		{"wp-cron with a trailing dot", "", "/wp-cron.php.", "/wp-cron.php.", "it runs wp-cron.php"},
		{"outside the base path", "/blog", "/other/", "/other/", "it leaves the site's path"},
		{"sibling of the base path", "/blog", "/blogger/", "/blogger/", "it leaves the site's path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.EscapedPath())
				mu.Unlock()
				if r.URL.Path == tt.base+"/start" {
					w.Header().Set("Location", tt.location)
					w.WriteHeader(http.StatusFound)
				}
			}))
			defer srv.Close()

			res, err := New(mustParse(t, srv.URL+tt.base), &BasicAuth{Username: "u", Password: "p"}, "ua").Get(context.Background(), "/start")
			require.NoError(t, err)
			assert.Equal(t, srv.URL+tt.wantRedirect, res.RefusedRedirect)
			assert.Equal(t, tt.wantReason, res.RefusedReason)
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, []string{tt.base + "/start"}, paths, "the refused target gets no request")
		})
	}
}

func TestGetFollowsRedirectsWithAQueryString(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/login?redirect_to=%2Fabout", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	res, err := New(mustParse(t, srv.URL), nil, "ua").Get(context.Background(), "/start")
	require.NoError(t, err)
	assert.Equal(t, 200, res.Status)
	assert.Empty(t, res.RefusedRedirect)
}

func TestRefusal(t *testing.T) {
	tests := []struct {
		name, base, current, target, want string
	}{
		{"same", "https://example.com", "https://example.com/a", "https://example.com/b", ""},
		{"case", "https://example.com", "https://example.com/a", "https://EXAMPLE.com/b", ""},
		{"explicit default port", "https://example.com", "https://example.com/a", "https://example.com:443/b", ""},
		{"query", "https://example.com", "https://example.com/a", "https://example.com/b?x=1", ""},
		{"other host", "https://example.com", "https://example.com/a", "https://evil.example/b", "it goes to another host"},
		{"subdomain", "https://example.com", "https://example.com/a", "https://www.example.com/b", "it goes to another host"},
		{"other port", "https://example.com", "https://example.com/a", "https://example.com:8443/b", "it goes to another port"},
		{"https to http", "https://example.com", "https://example.com/a", "http://example.com/b", "it goes from https to http"},
		{"http to https", "http://example.com", "http://example.com/a", "https://example.com/b", ""},
		{"http to https, custom port", "http://example.com:8080", "http://example.com:8080/a", "https://example.com/b", "it goes to another port"},
		{"https back to http after upgrade", "http://example.com", "https://example.com/a", "http://example.com/b", "it goes from https to http"},
		{"other scheme", "https://example.com", "https://example.com/a", "ftp://example.com/b", "it goes to another host"},
		{"userinfo", "https://example.com", "https://example.com/a", "https://u:p@example.com/b", "the URL contains credentials"},
		{"wp-cron", "https://example.com", "https://example.com/a", "https://example.com/wp-cron.php", "it runs wp-cron.php"},
		{"wp-cron with space", "https://example.com", "https://example.com/a", "https://example.com/wp-cron.php%20", "it runs wp-cron.php"},
		{"wp-cron with semicolon", "https://example.com", "https://example.com/a", "https://example.com/wp-cron.php;x", "it runs wp-cron.php"},
		{"base path", "https://example.com/blog", "https://example.com/blog/a", "https://example.com/blog/b", ""},
		{"base path itself", "https://example.com/blog", "https://example.com/blog/a", "https://example.com/blog", ""},
		{"outside base path", "https://example.com/blog", "https://example.com/blog/a", "https://example.com/shop/", "it leaves the site's path"},
		{"encoded base path escape", "https://example.com/blog", "https://example.com/blog/a", "https://example.com/blog%2F..%2Fshop", "it leaves the site's path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := New(mustParse(t, tt.base), nil, "ua")
			assert.Equal(t, tt.want, p.refusal(mustParse(t, tt.current), mustParse(t, tt.target)))
		})
	}
}

func TestSendsCredentialsOnlyToTheBaseHost(t *testing.T) {
	p := New(mustParse(t, "https://example.com"), &BasicAuth{Username: "u", Password: "p"}, "ua")
	assert.True(t, p.sendsCredentials(mustParse(t, "https://example.com/a")))
	assert.False(t, p.sendsCredentials(mustParse(t, "http://example.com/a")))
	assert.False(t, p.sendsCredentials(mustParse(t, "https://evil.example/a")))
	assert.False(t, p.sendsCredentials(mustParse(t, "https://example.com.evil.example/a")))

	h := New(mustParse(t, "http://example.com"), &BasicAuth{Username: "u", Password: "p"}, "ua")
	assert.True(t, h.sendsCredentials(mustParse(t, "http://example.com/a")))
	assert.True(t, h.sendsCredentials(mustParse(t, "https://example.com/a")))
}

func TestGetReadsAtMostOneMegabyteOfBody(t *testing.T) {
	var written atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		chunk := make([]byte, 64<<10)
		for range 200 {
			n, err := w.Write(chunk)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	res, err := New(mustParse(t, srv.URL), nil, "ua").Get(context.Background(), "/")
	require.NoError(t, err)
	assert.Equal(t, 200, res.Status)
	assert.Less(t, written.Load(), int64(12<<20), "the server must see the connection close early")
}

func TestGetTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)

	p := New(mustParse(t, srv.URL), nil, "ua")
	p.timeout = 50 * time.Millisecond
	_, err := p.Get(context.Background(), "/")
	require.Error(t, err)
	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
}

func TestDefaultTimeoutIsTenSeconds(t *testing.T) {
	assert.Equal(t, 10*time.Second, New(mustParse(t, "https://example.com"), nil, "ua").timeout)
}

func TestGetCancelledContextIsNotAToolError(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	_, err := New(mustParse(t, srv.URL), nil, "ua").Get(ctx, "/")
	require.ErrorIs(t, err, context.Canceled)
	var te *domain.ToolError
	assert.NotErrorAs(t, err, &te)
}

func TestGetNetworkFailures(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		base := srv.URL
		srv.Close()
		_, err := New(mustParse(t, base), nil, "ua").Get(context.Background(), "/")
		require.Error(t, err)
		assert.Equal(t, domain.KindFailed, domain.KindOf(err))
		assert.Contains(t, err.Error(), "refused")
	})
	t.Run("untrusted certificate", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.NotFoundHandler())
		defer srv.Close()
		_, err := New(mustParse(t, srv.URL), nil, "ua").Get(context.Background(), "/")
		require.Error(t, err)
		assert.Equal(t, domain.KindFailed, domain.KindOf(err))
		assert.Contains(t, err.Error(), "certificate")
	})
	t.Run("certificate for another host", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.NotFoundHandler())
		defer srv.Close()
		addr := mustParse(t, srv.URL).Host
		tr := srv.Client().Transport.(*http.Transport).Clone()
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		p := New(mustParse(t, "https://wrong.example"), nil, "ua")
		p.client.Transport = tr
		_, err := p.Get(context.Background(), "/")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "isn't valid for")
	})
}

func TestGetSaysWhetherTheRequestCarriedBasicAuth(t *testing.T) {
	tests := []struct {
		name string
		auth *BasicAuth
		want bool
	}{
		{"http_auth configured", &BasicAuth{Username: "u", Password: "p"}, true},
		{"no http_auth", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sent atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _, ok := r.BasicAuth()
				sent.Store(ok)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			res, err := New(mustParse(t, srv.URL), tt.auth, "ua").Get(context.Background(), "/")

			require.NoError(t, err)
			assert.Equal(t, tt.want, res.Authenticated)
			assert.Equal(t, sent.Load(), res.Authenticated, "the flag matches what the server received")
		})
	}
}
