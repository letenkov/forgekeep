package export

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/github"
	"github.com/letenkov/forgekeep/internal/plan"
)

type fakeAPI func(*http.Request) *http.Response

func (f fakeAPI) RoundTrip(req *http.Request) (*http.Response, error) { return f(req), nil }

func collectFixture(t *testing.T, p plan.Plan, f fakeAPI) (Report, string) {
	t.Helper()
	var out bytes.Buffer
	c := Collector{Plan: p, Objects: t.TempDir(), HTTP: &http.Client{Transport: f},
		Access: func(ctx context.Context, h *http.Client, a plan.Account) (github.Client, error) {
			return github.Client{HTTP: h, Token: "fixture-" + a.Login}, nil
		}}
	report, err := c.Capture(t.Context(), &out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "fixture-") || strings.Contains(out.String(), "PRIVATE KEY") {
		t.Fatal("credential in output")
	}
	for oid, n := range report.Objects {
		data, err := os.ReadFile(filepath.Join(c.Objects, oid[:2], oid))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != oid || int64(len(data)) != n {
			t.Fatal("object mismatch")
		}
	}
	return report, out.String()
}

func TestProfileScopeAndProjects(t *testing.T) {
	org := &plan.Organization{Org: discovery.Org{Login: "demo", Explicit: true}}
	accounts := []plan.Account{}
	for _, name := range []string{"alice", "bob"} {
		accounts = append(accounts, plan.Account{Login: name, Mode: "auth", Organizations: map[string]*plan.Organization{
			"demo": org, "other": {Org: discovery.Org{Login: "other", Membership: true}},
		}})
	}
	p := plan.Plan{Profiles: accounts, Extras: &plan.Extras{Accounts: true, Orgs: "demo", Bytes: 4096}}
	report, data := collectFixture(t, p, func(req *http.Request) *http.Response {
		name := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer fixture-")
		if name != "alice" && name != "bob" {
			t.Fatal("wrong client")
		}
		path := req.URL.Path
		if strings.Contains(path, "other") {
			t.Fatal("unauthorized organization")
		}
		switch path {
		case "/users/" + name:
			return response(200, `{"id":1,"node_id":"user","token":"fixture-abc"}`)
		case "/orgs/demo":
			return response(200, `{"id":2,"node_id":"org"}`)
		case "/orgs/demo/teams":
			if name == "bob" {
				return response(403, "denied")
			}
		case "/gists":
			return response(200, `[{"id":"abc"}]`)
		case "/gists/abc/commits":
			return response(200, `[{"version":"def"},{"version":"fed"}]`)
		case "/gists/abc/def", "/gists/abc/fed":
			return response(200, `{"files":{"sample":{"content":"-----BEGIN PRIVATE KEY-----"}}}`)
		case "/graphql":
			var input struct {
				Variables map[string]any
				Query     string
			}
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			nodes := "[]"
			id := input.Variables["id"]
			switch {
			case id == "org" && name == "alice":
				nodes = `[{"id":"board"}]`
			case id == "board" && strings.Contains(input.Query, "items:fields"):
				nodes = `[{"id":"field"}]`
			case id == "board":
				nodes = `[{"id":"i1","content":{"__typename":"Issue","repository":{"nameWithOwner":"demo/one"}}},
 {"id":"i2","content":{"__typename":"PullRequest","repository":{"nameWithOwner":"demo/two"}}}]`
			case id == "i1" || id == "i2":
				nodes = `[{"field":{"id":"field"},"text":"ship"}]`
			}
			return response(200, `{"data":{"node":{"items":{"nodes":`+nodes+`,"pageInfo":{"hasNextPage":false}}}}}`)
		}
		return response(200, "[]")
	})
	if report.Failed || report.Rows["alice:org/demo:teams"].Status != "empty" ||
		report.Rows["bob:org/demo:teams"].Status != "denied" || report.Rows["alice:org/demo:items"].Count != 2 ||
		report.Rows["alice:org/demo:values"].Count != 2 || report.Rows["bob:user/bob:gist_revisions"].Count != 2 {
		t.Fatal("incorrect coverage")
	}
	for _, part := range []string{"demo/one", "demo/two", `"parent":"board"`, `"parent":"i1"`, "[redacted]"} {
		if !strings.Contains(data, part) {
			t.Fatal("missing", part)
		}
	}
	p.Extras.Orgs = "other"
	if Validate(p) == nil {
		t.Fatal("accepted implicit scope")
	}
}

func zipFile(t *testing.T, body string) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create("file")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, body); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestActionsPagesAndLimits(t *testing.T) {
	p := plan.Plan{Profiles: []plan.Account{{Login: "alice"}}, Extras: &plan.Extras{
		Runs: 1, Logs: 1, Artifacts: 2, Pages: 1, Bytes: 4096,
	}, Repos: []*plan.Entry{{Repo: discovery.Repo{ID: 1, Name: "alice/r"}, Sources: map[string][]string{"api": {"alice"}}}}}
	f := func(req *http.Request) *http.Response {
		switch req.URL.Path {
		case "/repos/alice/r":
			return response(200, `{"id":1,"has_pages":true}`)
		case "/repos/alice/r/pages":
			return response(200, `{"source":{"branch":"main"}}`)
		case "/repos/alice/r/actions/runs":
			return response(200, `{"total_count":2,"workflow_runs":[{"id":5},{"id":6}]}`)
		case "/repos/alice/r/actions/runs/5/logs":
			return response(410, "")
		case "/repos/alice/r/actions/artifacts":
			if req.URL.Query().Get("name") == "github-pages" {
				return response(200, `{"total_count":1,"artifacts":[{"id":8,"name":"github-pages"}]}`)
			}
			return response(200, `{"total_count":2,"artifacts":[{"id":7,"expired":true},{"id":9}]}`)
		case "/repos/alice/r/actions/artifacts/8/zip":
			res := response(302, "")
			res.Header.Set("Location", "https://sample.blob.core.windows.net/download?sig=temporary")
			return res
		case "/repos/alice/r/actions/artifacts/9/zip":
			return response(200, zipFile(t, "fixture-alice"))
		case "/download":
			if req.Header.Get("Authorization") != "" {
				t.Fatal("redirect leaked credentials")
			}
			return response(200, zipFile(t, "page"))
		default:
			t.Fatal("unexpected request", req.URL.Path)
			return nil
		}
	}
	r, data := collectFixture(t, p, f)
	key := "alice:repo/alice/r:"
	if r.Failed || r.Rows[key+"runs"].Count != 1 || r.Rows[key+"logs"].Status != "expired" ||
		r.Rows[key+"artifacts"].Gaps["expired"] != 1 || r.Rows[key+"artifacts"].Gaps["redacted"] != 1 ||
		r.Rows[key+"pages_source"].Count != 1 || r.Rows[key+"pages_build"].Count != 1 ||
		len(r.Objects) != 1 || strings.Contains(data, "temporary") {
		t.Fatal("incorrect artifact handling")
	}
	p.Extras.Bytes = 1
	r, _ = collectFixture(t, p, f)
	if len(r.Objects) != 0 || r.Rows[key+"pages_build"].Status != "limited" {
		t.Fatal("ignored cap")
	}
}

func TestRegistry(t *testing.T) {
	p := plan.Plan{Profiles: []plan.Account{{Login: "alice"}}, Extras: &plan.Extras{Images: 1, Bytes: 4096}}
	digest := func(v string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(v))) }
	manifest := fmt.Sprintf(`{"config":{"digest":"%s"},"layers":[{"digest":"%s"}]}`, digest("{}"), digest("layer"))
	f := func(req *http.Request) *http.Response {
		switch req.URL.Path {
		case "/user/packages":
			return response(200, `[{"id":1,"name":"demo"}]`)
		case "/user/packages/container/demo/versions":
			return response(200, fmt.Sprintf(`[{"id":2,"name":"%s"}]`, digest(manifest)))
		case "/token":
			return response(200, `{"token":"fixture-registry"}`)
		}
		if req.URL.Host != "ghcr.io" || req.Header.Get("Authorization") != "Bearer fixture-registry" {
			t.Fatal("registry token")
		}
		switch req.URL.Path {
		case "/v2/alice/demo/manifests/" + digest(manifest):
			return response(200, manifest)
		case "/v2/alice/demo/blobs/" + digest("{}"):
			return response(200, "{}")
		case "/v2/alice/demo/blobs/" + digest("layer"):
			return response(200, "layer")
		}
		t.Fatal(req.URL.Path)
		return nil
	}
	r, _ := collectFixture(t, p, f)
	if r.Failed || len(r.Objects) != 3 || r.Rows["alice:user/alice:images"].Count != 1 {
		t.Fatal("incomplete image")
	}
}

func TestPackages(t *testing.T) {
	p := plan.Plan{Profiles: []plan.Account{{Login: "alice"}}, Extras: &plan.Extras{Packages: 1, Bytes: 4096}}
	hash := sha512.Sum512([]byte("package"))
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(hash[:])
	f := func(req *http.Request) *http.Response {
		switch req.URL.Path {
		case "/user/packages":
			if req.URL.Query().Get("package_type") == "npm" {
				return response(200, `[{"id":11,"name":"demo"}]`)
			}
			return response(200, "[]")
		case "/user/packages/npm/demo/versions":
			return response(200, `[{"id":12,"name":"1.0.0"}]`)
		case "/@alice/demo":
			return response(200, fmt.Sprintf(`{"versions":{"1.0.0":{"dist":{
 "tarball":"https://npm.pkg.github.com/download","integrity":"%s"}}}}`, integrity))
		case "/download":
			return response(200, "package")
		default:
			t.Fatal(req.URL.Path)
			return nil
		}
	}
	r, _ := collectFixture(t, p, f)
	if r.Failed || len(r.Objects) != 1 {
		t.Fatal("missing package")
	}
	integrity = "sha512-invalid"
	r, _ = collectFixture(t, p, f)
	if !r.Failed || len(r.Objects) != 0 {
		t.Fatal("accepted invalid package")
	}
}

func TestActionsIncompletePages(t *testing.T) {
	entry := &plan.Entry{Repo: discovery.Repo{ID: 1, Name: "alice/r"}, Sources: map[string][]string{"api": {"alice"}}}
	p := plan.Plan{Profiles: []plan.Account{{Login: "alice"}}, Extras: &plan.Extras{Runs: 2, Bytes: 4096}, Repos: []*plan.Entry{entry}}
	for name, body := range map[string]string{
		"missing total": `{"workflow_runs":[]}`,
		"repeated page": `{"total_count":2,"workflow_runs":[{"id":5}]}`,
		"wrong total":   `{"total_count":0,"workflow_runs":[{"id":5}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			report, _ := collectFixture(t, p, func(req *http.Request) *http.Response {
				if req.URL.Path == "/repos/alice/r" {
					return response(200, `{"id":1}`)
				}
				return response(200, body)
			})
			if !report.Failed {
				t.Error("accepted inconsistent runs")
			}
		})
	}
	entry.Sources["api"] = []string{"unknown"}
	if Validate(p) == nil {
		t.Error("accepted unknown profile")
	}
}

func TestDownloadRedirectPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		allowed      bool
	}{
		{"storage", "https://objects.githubusercontent.com/item", true},
		{"plaintext", "http://objects.githubusercontent.com/item", false},
		{"other host", "https://example.invalid/item", false},
		{"custom port", "https://objects.githubusercontent.com:8443/item", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			h := &http.Client{Transport: fakeAPI(func(r *http.Request) *http.Response {
				calls++
				if calls == 1 {
					if r.Header.Get("Authorization") != "Bearer synthetic" {
						t.Fatal("missing initial authorization")
					}
					res := response(302, "")
					res.Header.Set("Location", tc.target)
					return res
				}
				if !tc.allowed || calls != 2 || r.URL.String() != tc.target {
					t.Fatal("unexpected redirect")
				}
				for _, key := range []string{"Authorization", "Cookie", "Referer"} {
					if r.Header.Get(key) != "" {
						t.Fatalf("forwarded %s", key)
					}
				}
				return response(200, "ok")
			})}
			s := session{ctx: t.Context(), Collector: Collector{HTTP: h}}
			res, err := s.fetch("https://api.github.com/start", "Bearer synthetic", "application/octet-stream")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if (res.StatusCode == 200) != tc.allowed {
				t.Fatal("redirect policy mismatch")
			}
		})
	}
}
