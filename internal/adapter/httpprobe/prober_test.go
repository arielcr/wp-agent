package httpprobe

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
		"/wp-cron.php", "/WP-Cron.php", "/a/wp-cron.php/b", "/wp%2dcron.php", "/wp-cron%2Ephp",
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
	assert.Empty(t, res.RedirectHost)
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
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer srv.Close()

	p := New(mustParse(t, srv.URL), &BasicAuth{Username: "u", Password: "p"}, "ua")
	res, err := p.Get(context.Background(), "/")
	require.NoError(t, err)
	assert.Equal(t, http.StatusFound, res.Status)
	assert.Equal(t, mustParse(t, other.URL).Host, res.RedirectHost)
	assert.Equal(t, srv.URL+"/", res.URL)
	assert.Zero(t, otherHits.Load())
}

func TestFollows(t *testing.T) {
	tests := []struct {
		name, base, current, target string
		want                        bool
	}{
		{"same", "https://example.com", "https://example.com/a", "https://example.com/b", true},
		{"case", "https://example.com", "https://example.com/a", "https://EXAMPLE.com/b", true},
		{"explicit default port", "https://example.com", "https://example.com/a", "https://example.com:443/b", true},
		{"other host", "https://example.com", "https://example.com/a", "https://evil.example/b", false},
		{"subdomain", "https://example.com", "https://example.com/a", "https://www.example.com/b", false},
		{"other port", "https://example.com", "https://example.com/a", "https://example.com:8443/b", false},
		{"https to http", "https://example.com", "https://example.com/a", "http://example.com/b", false},
		{"http to https", "http://example.com", "http://example.com/a", "https://example.com/b", true},
		{"http to https, custom port", "http://example.com:8080", "http://example.com:8080/a", "https://example.com/b", false},
		{"https back to http after upgrade", "http://example.com", "https://example.com/a", "http://example.com/b", false},
		{"other scheme", "https://example.com", "https://example.com/a", "ftp://example.com/b", false},
		{"userinfo", "https://example.com", "https://example.com/a", "https://u:p@example.com/b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := New(mustParse(t, tt.base), nil, "ua")
			assert.Equal(t, tt.want, p.follows(mustParse(t, tt.current), mustParse(t, tt.target)))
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
