package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }
func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func TestFailures(t *testing.T) {
	for _, tc := range []struct {
		status, calls int
		want          string
	}{
		{401, 1, "denied"}, {403, 1, "denied"}, {404, 1, "inaccessible"}, {429, 3, "rate limited"}, {503, 3, "temporary"},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			calls := 0
			c := Client{Token: "secret", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
				calls++
				res := reply(tc.status, "secret")
				if tc.calls == 3 {
					res.Header.Set("Retry-After", "0")
				}
				return res
			})}}
			_, err := c.Get(t.Context(), "/user", new(any))
			if calls != tc.calls || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}
func TestBadLinks(t *testing.T) {
	for _, link := range []string{"https://example.invalid/repos?page=2", "http://api.github.com/repos?page=2",
		host + "/repos?page=3", host + "/repos?page=1", host + "/repos?cursor=a", host + "/other?page=2"} {
		calls := 0
		c := Client{Token: "secret", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
			calls++
			if r.URL.Host != "api.github.com" || calls > 2 {
				t.Fatal("unexpected request")
			}
			res := reply(200, "[]")
			res.Header.Set("Link", fmt.Sprintf(`<%s>; rel="next"`, link))
			return res
		})}}
		if Pages(t.Context(), c, "/repos", func(int) error { return nil }) == nil {
			t.Fatal(link)
		}
	}
}
func TestSecondaryLimitCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
		return reply(403, "secondary rate limit")
	})}}
	if _, err := c.Get(ctx, "/user", new(any)); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
	h := http.Header{}
	h.Set("X-RateLimit-Remaining", "0")
	h.Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Unix()+60, 10))
	if d := retryDelay(h, 0); d < 58*time.Second || d > time.Minute {
		t.Fatal(d)
	}
}

func TestRetryAndRedirect(t *testing.T) {
	calls := 0
	c := Client{Token: "secret", HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
		calls++
		switch calls {
		case 1:
			res := reply(429, "limited")
			res.Header.Set("Retry-After", "0")
			return res
		case 2:
			return reply(200, "[]")
		case 3:
			res := reply(302, "")
			res.Header.Set("Location", "https://example.invalid/")
			return res
		default:
			t.Fatal("redirect followed")
			return nil
		}
	})}}
	if _, err := c.Get(t.Context(), "/user", new(any)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(t.Context(), "/user", new(any)); err == nil || calls != 3 {
		t.Fatal("expected blocked redirect")
	}
}

func TestRepositoryPageBinding(t *testing.T) {
	calls := 0
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(req *http.Request) *http.Response {
		calls++
		res := reply(200, "[]")
		res.Header.Set("Link", `<https://api.github.com/repositories/9/issues?page=2>; rel="next"`)
		return res
	})}}
	if err := RepositoryPages(t.Context(), c, "/repos/demo/project/issues", 42, func(int) error { return nil }); err == nil || calls != 1 {
		t.Fatal("cross-repository link accepted")
	}
}

func TestNextPreservesSelection(t *testing.T) {
	calls := 0
	c := Client{HTTP: &http.Client{Transport: roundTrip(func(req *http.Request) *http.Response {
		calls++
		if req.URL.Query().Get("state") != "all" || req.URL.Query().Get("per_page") != "100" {
			t.Fatal("lost filters")
		}
		res := reply(200, "[]")
		if calls == 1 {
			res.Header.Set("Link", `<https://api.github.com/repos/next/project/issues?page=2>; rel="next"`)
		} else {
			res.Header.Set("Link", `<https://api.github.com/repos/next/project/issues?page=1>; rel="prev"`)
		}
		return res
	})}}
	if err := Pages(t.Context(), c, "/repos/next/project/issues?state=all", func(int) error { return nil }); err != nil || calls != 2 {
		t.Fatalf("pagination: %v requests: %d", err, calls)
	}
}

func TestAPIProfilesIgnoreSharedCookies(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(host)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "synthetic"}})
	h := &http.Client{Jar: jar, Transport: roundTrip(func(req *http.Request) *http.Response {
		if req.Header.Get("Cookie") != "" {
			t.Error("shared cookie sent to API")
		}
		return reply(200, "{}")
	})}
	c := Client{HTTP: h}
	if _, err := c.Get(t.Context(), "/user", new(any)); err != nil {
		t.Fatal(err)
	}
	if err := c.GraphQL(t.Context(), "query { viewer { login } }", nil, new(any)); err != nil {
		t.Fatal(err)
	}
	if h.Jar != jar {
		t.Fatal("modified shared HTTP client")
	}
}
