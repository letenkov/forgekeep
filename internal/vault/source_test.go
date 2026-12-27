package vault

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/plan"
)

type synthetic func(*http.Request) (*http.Response, error)

func (f synthetic) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCheckSource(t *testing.T) {
	t.Setenv("FORGEKEEP_FIXTURE", "isolated")
	calls := 0
	h := &http.Client{Transport: synthetic(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "Bearer isolated" {
			t.Fatal("wrong profile")
		}
		body := `{"login":"sample"}`
		if req.URL.Path == "/repos/sample/r" {
			body = `{"id":42,"full_name":"sample/r","has_wiki":true}`
		} else if req.URL.Path != "/user" {
			t.Fatal("unexpected endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	a := plan.Account{Login: "sample", Mode: "auth", Env: "FORGEKEEP_FIXTURE"}
	e := &plan.Entry{Repo: discovery.Repo{ID: 41, Name: "sample/r"}}
	if _, err := GitHub(h)(t.Context(), e, a); err == nil {
		t.Fatal("wrong ID")
	}
	e.ID = 42
	s, err := GitHub(h)(t.Context(), e, a)
	if err != nil || !s.Wiki || s.URL != "https://github.com/sample/r.git" || calls != 4 {
		t.Fatal("source check failed")
	}
}
