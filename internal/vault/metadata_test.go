package vault

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

func TestMetadataLifecycle(t *testing.T) {
	opt, _ := setup(t)
	var p plan.Plan
	if err := read(opt.Plan, &p); err != nil {
		t.Fatal(err)
	}
	if err := validate(plan.Plan{Version: 1, Counts: p.Counts, Profiles: p.Profiles, Repos: p.Repos, Metadata: true}); err == nil {
		t.Fatal("missing API source")
	}
	p.Repos[0].Sources["api"] = []string{"test"}
	if err := gitstore.WriteJSON(opt.Plan, p); err != nil {
		t.Fatal(err)
	}
	opt.Metadata = true
	denied := true
	opt.HTTP = &http.Client{Transport: synthetic(func(req *http.Request) (*http.Response, error) {
		status := 200
		raw := "[]"
		switch req.URL.Path {
		case "/repos/test/example":
			raw = `{"id":1,"full_name":"test/example"}`
		case "/repos/test/example/labels":
			if denied {
				status = 403
			}
		case "/repos/test/example/issues":
			if req.URL.Query().Get("since") == "" {
				raw = `[{"id":123}]`
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})}
	first := execute(t, opt, false)
	if _, err := os.Stat(filepath.Join(first, "COMPLETE")); !os.IsNotExist(err) {
		t.Fatal("false completion")
	}
	matches, err := filepath.Glob(filepath.Join(first, "partial-1-*", "metadata", "summary.json"))
	if err != nil || len(matches) != 1 {
		t.Fatal("partial data unavailable")
	}
	denied = false
	resume := Options{HTTP: opt.HTTP, Run: first, Resolve: opt.Resolve}
	execute(t, resume, true)
	execute(t, Options{Run: first}, true)
	opt.Metadata = false
	opt.Previous = first
	second := execute(t, opt, true)
	file := filepath.Join(second, "repos", "1", "metadata", "issues.jsonl")
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), "123") {
		t.Fatal("lost prior issue")
	}
	if err := os.WriteFile(file, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	execute(t, Options{Run: second}, false)
	opt.Previous = second
	execute(t, opt, false)
}
