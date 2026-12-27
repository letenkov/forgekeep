package export

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/letenkov/forgekeep/internal/github"
)

type fixture struct {
	t                *testing.T
	partial, corrupt bool
	since            string
}

func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func (f *fixture) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "release-assets.githubusercontent.com" {
		if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			f.t.Fatal("credentials on redirect")
		}
		if f.corrupt {
			return response(200, "bad"), nil
		}
		return response(200, "two"), nil
	}
	if req.URL.Host != "api.github.com" || req.Header.Get("Authorization") != "Bearer fixture-secret" {
		f.t.Fatal("unexpected target")
	}
	body := "[]"
	path := strings.TrimPrefix(req.URL.Path, "/repos/demo/project")
	path = strings.TrimPrefix(path, "/repositories/42")
	switch path {
	case "":
		body = `{"id":42,"node_id":"project","description":"text","topics":["go"],"has_discussions":true}`
	case "/comments", "/labels", "/milestones", "/pulls/comments", "/pulls/7/reviews":
		body = `[{"id":21}]`
	case "/issues":
		f.since = req.URL.Query().Get("since")
		body = `[{"id":9007199254740993,"body":"https://github.com/user-attachments/files/image?sig=temporary"},{"id":8,"number":7,"pull_request":{}}]`
		if f.since != "" {
			body = `[{"id":3}]`
		}
	case "/issues/comments":
		if req.URL.Query().Get("page") == "1" {
			res := response(200, `[{"id":1}]`)
			res.Header.Set("Link", `<https://api.github.com/repositories/42/issues/comments?page=2>; rel="next"`)
			return res, nil
		}
		body = `[{"id":2}]`
	case "/pulls":
		body = `[{"id":7,"number":7,"node_id":"pr"}]`
	case "/graphql":
		if req.Method != "POST" {
			f.t.Fatal("GraphQL must use POST")
		}
		var payload struct{ Variables map[string]any }
		if json.NewDecoder(req.Body).Decode(&payload) != nil {
			f.t.Fatal("bad query")
		}
		id := payload.Variables["id"].(string)
		next := false
		child := map[string]string{"project": "discussion", "discussion": "comment", "comment": "reply", "pr": "thread", "thread": "review"}[id]
		if child == "" {
			f.t.Fatal("unexpected parent")
		}
		if id == "thread" || id == "comment" {
			if payload.Variables["after"] == nil {
				next = true
			} else if payload.Variables["after"] == "next" {
				child += "2"
			} else {
				f.t.Fatal("cursor")
			}
		}
		extra := ""
		if f.partial && id == "thread" {
			extra = `,"errors":[{"message":"fixture-secret"}]`
		}
		body = fmt.Sprintf(`{"data":{"node":{"items":{"nodes":[{"id":"%s"}],"pageInfo":{"hasNextPage":%t,"endCursor":"next"}}}}%s}`, child, next, extra)
	case "/releases":
		body = `[{"id":11},{"id":12}]`
	case "/releases/11/assets":
		body = `[{"id":31,"name":"file","size":3}]`
	case "/releases/12/assets":
		body = fmt.Sprintf(`[{"id":32,"name":"file","size":3,"digest":"sha256:%x"}]`, sha256.Sum256([]byte("two")))
	case "/releases/assets/31":
		body = "one"
	case "/releases/assets/32":
		res := response(302, "")
		res.Header.Set("Location", "https://release-assets.githubusercontent.com/blob?sig=temporary")
		return res, nil
	default:
		f.t.Fatalf("unexpected path %s", path)
	}
	return response(200, body), nil
}

func options(t *testing.T, f *fixture) Options {
	return Options{Client: github.Client{Token: "fixture-secret", HTTP: &http.Client{Transport: f}},
		Dir: filepath.Join(t.TempDir(), "metadata"), Objects: t.TempDir(), ID: 42, Name: "demo/project"}
}

func contents(t *testing.T, opt Options, kind string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(opt.Dir, kind+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "temporary") || strings.Contains(string(b), "fixture-secret") {
		t.Fatal("secret in report")
	}
	return string(b)
}

func TestCapture(t *testing.T) {
	f := &fixture{t: t}
	opt := options(t, f)
	if err := Capture(t.Context(), opt); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(opt.Dir, opt.Objects); err != nil {
		t.Fatal(err)
	}
	for kind, count := range map[string]int{"issues": 1, "pulls": 1, "comments": 2, "reviews": 1, "assets": 2, "thread_comments": 2, "replies": 2, "missing": 1} {
		if n := strings.Count(contents(t, opt, kind), "\n"); n != count {
			t.Errorf("%s count %d", kind, n)
		}
	}
	if !strings.Contains(contents(t, opt, "issues"), "9007199254740993") {
		t.Fatal("ID rounded")
	}
	for _, data := range []string{"one", "two"} {
		oid := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		file := filepath.Join(opt.Objects, oid[:2], oid)
		b, err := os.ReadFile(file)
		if err != nil || string(b) != data {
			t.Fatal("asset collision")
		}
		if err := os.WriteFile(file, []byte("bad"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Verify(opt.Dir, opt.Objects); err == nil {
		t.Fatal("accepted corrupt object")
	}
}

func TestPartial(t *testing.T) {
	for _, f := range []*fixture{{t: t, partial: true}, {t: t, corrupt: true}} {
		opt := options(t, f)
		if Capture(t.Context(), opt) == nil {
			t.Fatal("false success")
		}
		if f.corrupt && !strings.Contains(contents(t, opt, "missing"), "asset unavailable") {
			t.Fatal("missing asset")
		}
		if f.partial && !strings.Contains(contents(t, opt, "thread_comments"), "review2") {
			t.Fatal("lost partial nodes")
		}
	}
}

func TestIncremental(t *testing.T) {
	f := &fixture{t: t}
	first := options(t, f)
	if err := Capture(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	next := options(t, f)
	next.Previous = first.Dir
	if err := Capture(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	since, err := time.Parse(time.RFC3339, f.since)
	if err != nil || time.Since(since) < 10*time.Minute || strings.Count(contents(t, next, "issues"), "\n") != 2 {
		t.Fatal("overlap")
	}
	old := Summary{Started: time.Now(), Full: time.Now().Add(-8 * 24 * time.Hour)}
	if err := os.WriteFile(filepath.Join(first.Dir, "summary.json"), mustJSON(t, old), 0600); err != nil {
		t.Fatal(err)
	}
	next.Dir = filepath.Join(t.TempDir(), "full")
	if err := Capture(t.Context(), next); err != nil || f.since != "" {
		t.Fatal("expected full reconciliation")
	}
}
func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestInconsistentLists(t *testing.T) {
	for _, kind := range []string{"assets", "pulls"} {
		t.Run(kind, func(t *testing.T) {
			f := &fixture{t: t}
			opt := options(t, f)
			opt.Client.HTTP.Transport = fakeAPI(func(req *http.Request) *http.Response {
				switch {
				case kind == "assets" && strings.HasSuffix(req.URL.Path, "/releases"):
					return response(200, `[{"id":11,"assets":[{"id":33,"name":"lost"}]}]`)
				case kind == "pulls" && strings.HasSuffix(req.URL.Path, "/pulls"):
					return response(200, "[]")
				}
				res, _ := f.RoundTrip(req)
				return res
			})
			if err := Capture(t.Context(), opt); err == nil {
				t.Fatal("missing record accepted")
			}
			if kind == "assets" && !strings.Contains(contents(t, opt, "missing"), "lost") {
				t.Fatal("missing attachment not reported")
			}
		})
	}
}

func TestPrivateMetadataFields(t *testing.T) {
	opt := options(t, &fixture{t: t})
	opt.Client.HTTP.Transport = fakeAPI(func(req *http.Request) *http.Response {
		switch req.URL.Path {
		case "/repos/demo/project":
			return response(200, `{"id":42}`)
		case "/repos/demo/project/issues":
			return response(200, `[{"id":1,"body":"keep this text","details":[{"note":"fixture-secret"}],"url":"HTTPS://example.invalid/path?sig=temporary"}]`)
		}
		return response(200, "[]")
	})
	if err := Capture(t.Context(), opt); err != nil {
		t.Fatal(err)
	}
	raw := contents(t, opt, "issues")
	if !strings.Contains(raw, "keep this text") || !strings.Contains(raw, "[redacted]") || !strings.Contains(raw, "example.invalid/path") {
		t.Fatal("unexpected metadata filtering")
	}
}

func TestMetadataURLCleaning(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"https://example.invalid/path?query=ok#note", "https://example.invalid/path?query=ok#note"},
		{"HTTPS://example.invalid/path?SIG=temporary", "https://example.invalid/path"},
		{"https://example.invalid/path?sig=%zz", "https://example.invalid/path"},
		{"https://example.invalid/%zz?sig=temporary", "[redacted URL]"},
	} {
		if got := clean(tc.input, ""); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
