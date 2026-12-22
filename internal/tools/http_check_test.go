package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func okResponse(ttfb int, header http.Header) Response {
	return Response{URL: "https://example.com/", Status: 200, TTFB: ms(ttfb), Total: ms(ttfb + 80), Header: header}
}

func httpCheckSet(p Prober) *Set {
	u, _ := url.Parse("https://example.com")
	return New(Env{Prober: p, SiteURL: u})
}

func execHTTPCheck(t *testing.T, p Prober, params string) (resultFor, error) {
	t.Helper()
	res, err := httpCheckSet(p).httpCheck().Execute(context.Background(), json.RawMessage(params))
	return resultFor{res.Content, res.Summary, res.Facts, res.Warn}, err
}

type resultFor struct {
	Content, Summary string
	Facts            domain.Facts
	Warn             bool
}

func TestHTTPCheckHomePageMakesThreeRequests(t *testing.T) {
	third := http.Header{
		"Cache-Control": {"max-age=60"},
		"X-Cache":       {"HIT"},
		"Server":        {"nginx"},
		"Set-Cookie":    {"session=abc"},
		"X-Secret":      {"nope"},
	}
	p := newFakeProber(t).
		Then("/", okResponse(300, http.Header{"X-Cache": {"MISS"}}), nil).
		Then("/", okResponse(100, http.Header{"X-Cache": {"MISS"}}), nil).
		Then("/", okResponse(200, third), nil)

	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)

	assert.Equal(t, []string{"/", "/", "/"}, p.Calls)
	require.NotNil(t, res.Facts.HomeResponse)
	assert.Equal(t, &domain.HomeResponseFacts{URL: "https://example.com/", Status: 200}, res.Facts.HomeResponse)
	require.NotNil(t, res.Facts.HomePage)
	assert.Equal(t, ms(200), res.Facts.HomePage.TTFB, "the median, not the first or the last")
	assert.Equal(t, http.Header{
		"Cache-Control": {"max-age=60"},
		"X-Cache":       {"HIT"},
		"Server":        {"nginx"},
	}, res.Facts.HomePage.Header, "headers come from the third response, allowlisted")
	assert.Empty(t, res.Facts.Missing)
	assert.Equal(t, "200, first byte in 200 ms", res.Summary)

	assert.Contains(t, res.Content, "https://example.com/")
	assert.Contains(t, res.Content, "Cache-Control: max-age=60")
	assert.Contains(t, res.Content, "measured from the machine running wp-agent")
	assert.Contains(t, res.Content, "Strict-Transport-Security")
	assert.NotContains(t, res.Content, "Set-Cookie")
	assert.NotContains(t, res.Content, "session=abc")
	assert.NotContains(t, res.Content, "X-Secret")
}

func TestHTTPCheckDefaultPathIsHome(t *testing.T) {
	for _, params := range []string{``, `null`, `{}`, `{"path":""}`, `{"path":"/"}`} {
		p := newFakeProber(t)
		for range 3 {
			p.Then("/", okResponse(100, nil), nil)
		}
		_, err := execHTTPCheck(t, p, params)
		require.NoError(t, err, params)
		assert.Len(t, p.Calls, 3, params)
	}
}

func TestHTTPCheckSaysNothingWhenSecurityHeadersArePresent(t *testing.T) {
	h := http.Header{
		"X-Content-Type-Options":    {"nosniff"},
		"X-Frame-Options":           {"SAMEORIGIN"},
		"Referrer-Policy":           {"no-referrer"},
		"Strict-Transport-Security": {"max-age=1"},
	}
	p := newFakeProber(t)
	for range 3 {
		p.Then("/", okResponse(100, h), nil)
	}
	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)
	assert.NotContains(t, res.Content, "Missing security headers")
}

func TestHTTPCheckOneFailedFollowUpUsesWhatThereIs(t *testing.T) {
	p := newFakeProber(t).
		Then("/", okResponse(100, http.Header{"X-Cache": {"MISS"}}), nil).
		Then("/", Response{}, &domain.ToolError{Kind: domain.KindTimeout, Message: "The site did not answer within 10s."}).
		Then("/", okResponse(300, http.Header{"X-Cache": {"HIT"}}), nil)

	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)
	require.NotNil(t, res.Facts.HomePage)
	assert.Equal(t, ms(200), res.Facts.HomePage.TTFB, "median of two is their mean")
	assert.Equal(t, "HIT", res.Facts.HomePage.Header.Get("X-Cache"))
	assert.Contains(t, res.Content, "Request 2 failed")
	assert.Contains(t, res.Content, "2 of 3 requests")
}

func TestHTTPCheckHealthyHomePageDoesNotWarn(t *testing.T) {
	p := newFakeProber(t)
	for range 3 {
		p.Then("/", okResponse(100, nil), nil)
	}
	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)
	assert.False(t, res.Warn)
}

func TestHTTPCheckFollowUpThatIsNotAHealthyAnswerIsLeftOut(t *testing.T) {
	p := newFakeProber(t).
		Then("/", okResponse(100, nil), nil).
		Then("/", Response{URL: "https://example.com/", Status: 503, TTFB: ms(900)}, nil).
		Then("/", okResponse(300, nil), nil)
	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)
	assert.Equal(t, ms(200), res.Facts.HomePage.TTFB)
	assert.Contains(t, res.Content, "Request 2 answered 503")
}

func TestHTTPCheckHomePageProblemsStopAfterOneRequest(t *testing.T) {
	tests := []struct {
		name       string
		res        Response
		err        error
		wantStatus int
		wantRedir  string
		wantWhy    string
		wantError  string
		wantReason string
		wantSum    string
	}{
		{
			name: "404", res: Response{URL: "https://example.com/", Status: 404, TTFB: ms(50), Total: ms(60)},
			wantStatus: 404, wantReason: "the home page answered 404", wantSum: "404, first byte in 50 ms",
		},
		{
			name: "500", res: Response{URL: "https://example.com/", Status: 500, TTFB: ms(70)},
			wantStatus: 500, wantReason: "the home page answered 500", wantSum: "500, first byte in 70 ms",
		},
		{
			name: "redirect elsewhere",
			res: Response{
				URL: "https://example.com/", Status: 302,
				RefusedRedirect: "http://example.com/", RefusedReason: "it goes from https to http",
			},
			wantStatus: 302, wantRedir: "http://example.com/", wantWhy: "it goes from https to http",
			wantReason: "the home page redirects to http://example.com/ and the redirect was not followed: it goes from https to http",
			wantSum:    "302, redirect to http://example.com/ refused",
		},
		{
			name:      "network error",
			err:       &domain.ToolError{Kind: domain.KindFailed, Message: "The site's certificate isn't valid for the host example.com."},
			wantError: "The site's certificate isn't valid for the host example.com.", wantReason: "the home page request failed",
			wantSum: "request failed",
		},
		{
			name:      "timeout",
			err:       &domain.ToolError{Kind: domain.KindTimeout, Message: "The site did not answer within 10s."},
			wantError: "The site did not answer within 10s.", wantReason: "the home page request failed",
			wantSum: "request failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newFakeProber(t).Then("/", tt.res, tt.err)
			res, err := execHTTPCheck(t, p, `{}`)
			require.NoError(t, err, "a site that is down is a finding, not a tool error")
			assert.True(t, res.Warn, "progress output warns about it")

			assert.Equal(t, []string{"/"}, p.Calls)
			require.NotNil(t, res.Facts.HomeResponse)
			assert.Equal(t, tt.wantStatus, res.Facts.HomeResponse.Status)
			assert.Equal(t, tt.wantRedir, res.Facts.HomeResponse.RefusedRedirect)
			assert.Equal(t, tt.wantWhy, res.Facts.HomeResponse.RefusedReason)
			assert.Equal(t, tt.wantError, res.Facts.HomeResponse.Error)
			assert.Nil(t, res.Facts.HomePage)
			require.Len(t, res.Facts.Missing, 1)
			m := res.Facts.Missing[0]
			assert.Equal(t, domain.FactHomePage, m.Kind)
			assert.False(t, m.Failed)
			assert.Contains(t, m.Reason, tt.wantReason)
			assert.Contains(t, res.Summary, tt.wantSum)
			assert.NotEmpty(t, res.Content)
		})
	}
}

func TestHTTPCheckCancelledContextIsAnError(t *testing.T) {
	p := newFakeProber(t).Then("/", Response{}, context.Canceled)
	_, err := execHTTPCheck(t, p, `{}`)
	require.ErrorIs(t, err, context.Canceled)
}

func TestHTTPCheckCancelledDuringFollowUpIsAnError(t *testing.T) {
	p := newFakeProber(t).
		Then("/", okResponse(100, nil), nil).
		Then("/", Response{}, context.Canceled)
	_, err := execHTTPCheck(t, p, `{}`)
	require.ErrorIs(t, err, context.Canceled)
}

func TestHTTPCheckOtherPathReturnsContentWithoutFacts(t *testing.T) {
	h := http.Header{"Content-Type": {"text/html"}, "Set-Cookie": {"a=b"}}
	p := newFakeProber(t).Then("/about/", Response{URL: "https://example.com/about/", Status: 200, TTFB: ms(90), Total: ms(150), Header: h}, nil)
	res, err := execHTTPCheck(t, p, `{"path":"/about/"}`)
	require.NoError(t, err)
	assert.Equal(t, []string{"/about/"}, p.Calls)
	assert.Equal(t, domain.Facts{}, res.Facts)
	assert.Contains(t, res.Content, "https://example.com/about/")
	assert.Contains(t, res.Content, "Content-Type: text/html")
	assert.NotContains(t, res.Content, "Set-Cookie")
	assert.Equal(t, "200, first byte in 90 ms", res.Summary)
}

func TestHTTPCheckOtherPathFailureIsAToolError(t *testing.T) {
	want := &domain.ToolError{Kind: domain.KindTimeout, Message: "The site did not answer within 10s."}
	p := newFakeProber(t).Then("/slow/", Response{}, want)
	res, err := execHTTPCheck(t, p, `{"path":"/slow/"}`)
	require.Error(t, err)
	assert.Equal(t, domain.KindTimeout, domain.KindOf(err))
	assert.Equal(t, domain.Facts{}, res.Facts)
}

func TestHTTPCheckOtherPathRedirectElsewhereIsReported(t *testing.T) {
	p := newFakeProber(t).Then("/old/", Response{URL: "https://example.com/old/", Status: 301, RefusedRedirect: "https://other.example/", RefusedReason: "it goes to another host"}, nil)
	res, err := execHTTPCheck(t, p, `{"path":"/old/"}`)
	require.NoError(t, err)
	assert.Contains(t, res.Content, "The page redirects to https://other.example/ and the redirect was not followed: it goes to another host.")
	assert.NotContains(t, res.Content, "another host,")
}

func TestHTTPCheckInvalidParams(t *testing.T) {
	tests := []string{`{"path":5}`, `{"host":"evil.example"}`, `{"path":"/","url":"x"}`, `[]`, `{`}
	for _, params := range tests {
		t.Run(params, func(t *testing.T) {
			p := newFakeProber(t)
			_, err := execHTTPCheck(t, p, params)
			require.Error(t, err)
			assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
			assert.Empty(t, p.Calls)
		})
	}
}

func TestHTTPCheckPassesProberRejectionsToTheModel(t *testing.T) {
	rejection := &domain.ToolError{Kind: domain.KindInvalidParams, Message: "Invalid path"}
	p := newFakeProber(t).Then("/wp-cron.php", Response{}, rejection)
	_, err := execHTTPCheck(t, p, `{"path":"/wp-cron.php"}`)
	require.Error(t, err)
	assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
}

func TestHTTPCheckDefinition(t *testing.T) {
	tool := httpCheckSet(newFakeProber(t)).httpCheck()
	assert.Equal(t, "http_check", tool.Name())
	assert.Equal(t, domain.PermissionReadOnly, tool.Permission())
	assert.NotEmpty(t, tool.Description())

	var schema struct {
		Type                 string                     `json:"type"`
		Properties           map[string]json.RawMessage `json:"properties"`
		AdditionalProperties *bool                      `json:"additionalProperties"`
	}
	require.NoError(t, json.Unmarshal(tool.Schema(), &schema))
	assert.Equal(t, "object", schema.Type)
	assert.Contains(t, schema.Properties, "path")
	require.NotNil(t, schema.AdditionalProperties)
	assert.False(t, *schema.AdditionalProperties)
}

func TestMedian(t *testing.T) {
	assert.Equal(t, ms(200), median([]time.Duration{ms(300), ms(100), ms(200)}))
	assert.Equal(t, ms(150), median([]time.Duration{ms(200), ms(100)}))
	assert.Equal(t, ms(100), median([]time.Duration{ms(100)}))
	in := []time.Duration{ms(3), ms(1), ms(2)}
	median(in)
	assert.Equal(t, []time.Duration{ms(3), ms(1), ms(2)}, in, "the input is not reordered")
}

func TestReportedHeadersHaveNoSetCookie(t *testing.T) {
	for _, h := range reportedHeaders {
		assert.NotEqual(t, "Set-Cookie", http.CanonicalHeaderKey(h))
		assert.Equal(t, http.CanonicalHeaderKey(h), h, "keep the list in canonical form")
	}
}

func TestHTTPCheckFollowUpRefusedRedirectIsNamed(t *testing.T) {
	p := newFakeProber(t).
		Then("/", okResponse(100, nil), nil).
		Then("/", Response{URL: "https://example.com/", Status: 302, RefusedRedirect: "https://example.com/wp-cron.php", RefusedReason: "it runs wp-cron.php"}, nil).
		Then("/", okResponse(300, nil), nil)
	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)
	assert.Contains(t, res.Content, "Request 2 redirected to https://example.com/wp-cron.php, which was not followed (it runs wp-cron.php), and was left out.")
}

func TestHTTPCheckHeaderValuesAreCut(t *testing.T) {
	long := strings.Repeat("\u00e9", 1500)
	h := http.Header{"X-Powered-By": {long}}
	p := newFakeProber(t)
	for range 3 {
		p.Then("/", okResponse(100, h), nil)
	}
	res, err := execHTTPCheck(t, p, `{}`)
	require.NoError(t, err)
	got := res.Facts.HomePage.Header.Get("X-Powered-By")
	assert.Equal(t, strings.Repeat("\u00e9", 999)+"\u2026", got)
	assert.Contains(t, res.Content, "X-Powered-By: "+got+"\n")
}

func TestHTTPCheckMissingSecurityHeadersOnlyFor200(t *testing.T) {
	p := newFakeProber(t).Then("/missing/", Response{URL: "https://example.com/missing/", Status: 404}, nil)
	res, err := execHTTPCheck(t, p, `{"path":"/missing/"}`)
	require.NoError(t, err)
	assert.NotContains(t, res.Content, "Missing security headers")
}

// With http_auth configured the prober marks its requests as authenticated, and
// the page-cache-miss rule needs to know whether the last one was.
func TestHTTPCheckRecordsWhetherTheRequestWasAuthenticated(t *testing.T) {
	tests := []struct {
		name          string
		authenticated bool
	}{
		{"http_auth configured", true},
		{"no http_auth", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := okResponse(100, http.Header{"X-Proxy-Cache": {"MISS"}})
			res.Authenticated = tt.authenticated
			p := newFakeProber(t)
			for range 3 {
				p.Then("/", res, nil)
			}

			got, err := execHTTPCheck(t, p, `{}`)

			require.NoError(t, err)
			require.NotNil(t, got.Facts.HomePage)
			assert.Equal(t, tt.authenticated, got.Facts.HomePage.Authenticated)
		})
	}
}

func TestHTTPCheckAuthenticatedFlagIsThatOfTheLastRequest(t *testing.T) {
	authed, plain := okResponse(100, nil), okResponse(100, nil)
	authed.Authenticated = true
	p := newFakeProber(t).Then("/", authed, nil).Then("/", authed, nil).Then("/", plain, nil)

	got, err := execHTTPCheck(t, p, `{}`)

	require.NoError(t, err)
	assert.False(t, got.Facts.HomePage.Authenticated, "the headers, and so the flag, come from the last response")
}
