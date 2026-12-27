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
