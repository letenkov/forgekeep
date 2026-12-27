package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
	"github.com/letenkov/forgekeep/internal/vault"
)

// Exercise the authenticated workflow without contacting GitHub. Only the API
// transport and the final Git remote are replaced.
func TestSelectedRepositoryRecovery(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "profiles.json")
	file := filepath.Join(dir, "plan.json")
	const profile = `{"profiles":[{"login":"sample-alfa","mode":"auth","token_env":"FORGEKEEP_INTEGRATION_TOKEN","include":["sample-alfa/selected"]}]}`
	if err := os.WriteFile(config, []byte(profile), 0600); err != nil {
		t.Fatal(err)
	}
	const selected = `{"id":42,"full_name":"sample-alfa/selected","private":true,"has_wiki":false}`
	const secret = "synthetic-integration-credential"
	t.Setenv("FORGEKEEP_INTEGRATION_TOKEN", secret)
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer "+secret {
			return nil, fmt.Errorf("unexpected request or credential")
		}
		switch r.URL.Path {
		case "/user":
			return response(200, `{"login":"sample-alfa"}`)
		case "/user/orgs":
			return response(200, "[]")
		case "/user/repos":
			return response(200, `[{"id":9,"full_name":"sample-alfa/other"},`+selected+"]")
		case "/repos/sample-alfa/selected":
			return response(200, selected)
		default:
			return nil, fmt.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	})}
	var output bytes.Buffer
	for _, args := range [][]string{{"doctor", "--config", config}, {"plan", "--config", config, "--out", file}} {
		output.Reset()
		var summary plan.Plan
		if run(args, client, &output) != 0 || strings.Contains(output.String(), secret) ||
			json.Unmarshal(output.Bytes(), &summary) != nil || summary.Partial || summary.Unique != 1 || summary.Private != 1 {
			t.Fatalf("%s returned an unexpected or unsafe summary", args[0])
		}
	}
	raw, err := os.ReadFile(file)
	var p plan.Plan
	if err != nil || bytes.Contains(raw, []byte(secret)) || json.Unmarshal(raw, &p) != nil ||
		len(p.Repos) != 1 || p.Repos[0].ID != 42 || p.Repos[0].Name != "sample-alfa/selected" {
		t.Fatal("expected only the selected repository and no credential in plan")
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	src := filepath.Join(dir, "source")
	gitOutput := func(path string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = path
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v %s", args[0], err, out)
		}
		return string(out)
	}
	gitOutput(dir, "init", "-b", "main", src)
	const body = "forgekeep recovery fixture\n"
	if err := os.WriteFile(filepath.Join(src, "sample.txt"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	gitOutput(src, "add", "sample.txt")
	gitOutput(src, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-m", "fixture")
	gitOutput(src, "tag", "v1")
	local := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(src), "/")}
	resolve := vault.GitHub(client)
	opt := vault.Options{
		Plan:    file,
		Vault:   filepath.Join(dir, "vault"),
		Workers: 1,
		HTTP:    client,
		Output:  &output,
		Resolve: func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
			s, err := resolve(ctx, e, a)
			if err != nil {
				return gitstore.Source{}, err
			}
			if s.URL != "https://github.com/sample-alfa/selected.git" || s.Token != secret || s.Wiki {
				return gitstore.Source{}, fmt.Errorf("unexpected Git source")
			}
			return gitstore.Source{URL: local.String()}, nil
		},
	}
	output.Reset()
	if err := vault.Execute(t.Context(), opt); err != nil {
		t.Fatal(err)
	}
	runDir := strings.TrimSpace(output.String())
	entries, err := os.ReadDir(filepath.Join(runDir, "repos"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "42" {
		t.Fatal("unexpected repository set in snapshot")
	}
	t.Setenv("FORGEKEEP_INTEGRATION_TOKEN", "")
	dest := filepath.Join(dir, "restored")
	for _, args := range [][]string{{"verify", runDir}, {"restore", runDir, "--repo", "sample-alfa/selected", "--to", dest}} {
		if run(args, nil, &output) != 0 {
			t.Fatalf("%s failed offline", args[0])
		}
	}
	repo := filepath.Join(dest, "repository")
	for _, args := range [][]string{{"symbolic-ref", "HEAD"}, {"show-ref"}} {
		if gitOutput(src, args...) != gitOutput(repo, args...) {
			t.Fatalf("mismatch for %s", args[0])
		}
	}
	data, err := os.ReadFile(filepath.Join(repo, "sample.txt"))
	if err != nil || string(data) != body {
		t.Fatal("restored file mismatch")
	}
}
