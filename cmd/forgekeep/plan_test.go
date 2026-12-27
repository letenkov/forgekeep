package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/plan"
)

func TestPlanAndDoctor(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	out := filepath.Join(dir, "plan")
	t.Setenv("TEST_FORGEKEEP", "fixture-secret")
	raw := `{"profiles":[{"login":"alpha","token_env":"TEST_FORGEKEEP","mode":"auth",
 "organizations":["hidden"],"include":["hidden/*"],"exclude":["hidden/no"]},
 {"login":"other","mode":"public"}]}`
	if err := os.WriteFile(config, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	h := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		public := strings.HasPrefix(r.URL.Path, "/users/other")
		if (r.Header.Get("Authorization") == "Bearer fixture-secret") == public {
			t.Fatal("credential scope")
		}
		switch r.URL.Path {
		case "/user":
			return response(200, `{"login":"alpha"}`)
		case "/user/repos":
			if r.URL.Query().Get("affiliation") != "owner,organization_member" {
				t.Fatal("affiliation")
			}
			return response(200, `[{"id":7,"full_name":"hidden/r","owner":{"type":"Organization"},"private":true}]`)
		case "/user/orgs", "/users/other/orgs":
			return response(200, "[]")
		case "/orgs/hidden/repos":
			return response(200, `[{"id":8,"full_name":"hidden/no"}]`)
		case "/users/other/repos":
			return response(403, "fixture-secret")
		default:
			t.Fatal(r.URL.Path)
			return nil, nil
		}
	})}
	var buf bytes.Buffer
	args := []string{"plan", "--config", config, "--out", out}
	if run(args, h, &buf) != 2 || run([]string{"doctor", "--config", config}, h, &buf) != 2 {
		t.Fatal("expected partial")
	}
	b, err := os.ReadFile(out)
	if err != nil || strings.Contains(string(b)+buf.String(), "fixture-secret") {
		t.Fatal("unsafe or missing report")
	}
	var p plan.Plan
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	o := p.Profiles[0].Organizations["hidden"]
	if !p.Partial || p.Unique != 1 || !o.Owner || o.Membership || !o.Explicit || o.Private != 1 ||
		o.Skips["hidden/no"] != "excluded" {
		t.Fatal("bad coverage")
	}
	if run(args, h, &buf) != 1 {
		t.Fatal("overwrote output")
	}
}

func TestOrganizationPagination(t *testing.T) {
	for _, tc := range []struct {
		name, membership, next string
		wantCode               int
	}{
		{"same organization", `{"login":"Team","id":42}`, "/organizations/42/repos", 0},
		{"other organization", `{"login":"Team","id":42}`, "/organizations/43/repos", 2},
		{"missing ID", `{"login":"Team"}`, "/organizations/42/repos", 2},
		{"different endpoint", `{"login":"Team","id":42}`, "/organizations/42/members", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := filepath.Join(t.TempDir(), "profiles.json")
			if err := os.WriteFile(config, []byte(`{"profiles":[{"login":"sample","mode":"public"}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			visited := false
			h := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/users/sample/repos":
					return response(200, "[]")
				case "/users/sample/orgs":
					return response(200, "["+tc.membership+"]")
				case "/orgs/Team/repos":
					res, err := response(200, `[{"id":1,"full_name":"team/one"}]`)
					res.Header = http.Header{"Link": {`<https://api.github.com` + tc.next + `?page=2>; rel="next"`}}
					return res, err
				case "/organizations/42/repos":
					if tc.wantCode != 0 || visited || r.URL.Query().Get("type") != "all" || r.URL.Query().Get("sort") != "full_name" {
						t.Fatal("unexpected second page")
					}
					visited = true
					return response(200, `[{"id":2,"full_name":"team/two"}]`)
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
					return nil, nil
				}
			})}
			var buf bytes.Buffer
			code := run([]string{"doctor", "--config", config}, h, &buf)
			var p plan.Plan
			if err := json.Unmarshal(buf.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			if code != tc.wantCode || p.Partial != (code == 2) || visited != (tc.wantCode == 0) || (visited && p.Unique != 2) {
				t.Fatalf("exit=%d partial=%v visited=%v unique=%d", code, p.Partial, visited, p.Unique)
			}
		})
	}
}
