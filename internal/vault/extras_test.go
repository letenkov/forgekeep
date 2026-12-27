package vault

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

func TestExtraResumeAndVerify(t *testing.T) {
	opt, _ := setup(t)
	var p plan.Plan
	if err := read(opt.Plan, &p); err != nil {
		t.Fatal(err)
	}
	p.Repos[0].Sources["api"] = []string{"test"}
	if err := gitstore.WriteJSON(opt.Plan, p); err != nil {
		t.Fatal(err)
	}
	opt.Extras = plan.Extras{Runs: 1, Bytes: 4096}
	bad := true
	opt.HTTP = &http.Client{Transport: synthetic(func(req *http.Request) (*http.Response, error) {
		body := `{"id":1}`
		switch req.URL.Path {
		case "/repos/test/example":
		case "/repos/test/example/actions/runs":
			body = `{"total_count":1,"workflow_runs":[{"id":2}]}`
			if bad {
				body = "invalid"
			}
		default:
			t.Fatalf("unexpected path %s", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	first := execute(t, opt, false)
	if _, err := os.Stat(filepath.Join(first, "COMPLETE")); !os.IsNotExist(err) {
		t.Fatal("false COMPLETE")
	}
	bad = false
	execute(t, Options{Run: first, HTTP: opt.HTTP, Resolve: opt.Resolve}, true)
	execute(t, Options{Run: first}, true)
	path := filepath.Join(first, "records.jsonl")
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(b, []byte(`"kind":"runs"`)) {
		t.Fatal("resume lost flags")
	}
	if err = os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	execute(t, Options{Run: first}, false)
}
