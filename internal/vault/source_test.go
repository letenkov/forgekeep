package vault

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/gitstore"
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

func TestSourceFailureKeepsJournalPrivate(t *testing.T) {
	opt, _ := setup(t)
	const marker = "synthetic-private-diagnostic"
	opt.Resolve = func(context.Context, *plan.Entry, plan.Account) (gitstore.Source, error) {
		return gitstore.Source{}, errors.New(marker)
	}
	var out bytes.Buffer
	opt.Output = &out
	err := Execute(t.Context(), opt)
	if err == nil || strings.Contains(err.Error()+out.String(), marker) {
		t.Fatal("expected sanitized failure")
	}
	run := strings.TrimSpace(out.String())
	journal, err := os.ReadFile(filepath.Join(run, "journal.jsonl"))
	if err != nil || bytes.Contains(journal, []byte(marker)) || !bytes.Contains(journal, []byte("source or identity unavailable")) {
		t.Fatal("unexpected journal contents")
	}
	if _, err := os.Lstat(filepath.Join(run, "COMPLETE")); !os.IsNotExist(err) {
		t.Fatal("unexpected completion")
	}
}
