package restore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
	"github.com/letenkov/forgekeep/internal/vault"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test", "GIT_COMMITTER_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_EMAIL=test@example.org")
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", args, b)
	}
	return strings.TrimSpace(string(b))
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

type transport struct{ runsStatus int }

func (tr transport) RoundTrip(req *http.Request) (*http.Response, error) {
	data := "[]"
	status := 200
	switch req.URL.Path {
	case "/repos/demo/project/actions/runs":
		status = tr.runsStatus
		data = `{"total_count":0,"workflow_runs":[]}`
	case "/repos/demo/project":
		data = `{"id":42,"full_name":"demo/project"}`
	case "/repos/demo/project/issues":
		data = `[{"id":11,"title":"<script>alert(1)</script>","body":"hello"}]`
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(data))}, nil
}

func setup(t *testing.T) (vault.Options, string) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.git")
	git(t, dir, "init", "-b", "topic", src)
	wiki := filepath.Join(dir, "src.wiki.git")
	git(t, dir, "init", "-b", "master", wiki)
	write(t, filepath.Join(wiki, "Home.md"), "Wiki")
	git(t, wiki, "add", ".")
	git(t, wiki, "commit", "-m", "wiki")
	e := &plan.Entry{Repo: discovery.Repo{ID: 42, Name: "demo/project"}, Sources: map[string][]string{
		"git": {"demo"}, "api": {"demo"},
	}}
	p := plan.Plan{Version: 1, Counts: plan.Counts{Unique: 1}, Profiles: []plan.Account{{Login: "demo", Mode: "public"}},
		Repos: []*plan.Entry{e}}
	opt := vault.Options{Plan: filepath.Join(dir, "plan.json"), Vault: filepath.Join(dir, "vault проверка"),
		Metadata: true, HTTP: &http.Client{Transport: transport{}}}
	if err := gitstore.WriteJSON(opt.Plan, p); err != nil {
		t.Fatal(err)
	}
	opt.Resolve = func(context.Context, *plan.Entry, plan.Account) (gitstore.Source, error) {
		path := filepath.ToSlash(src)
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		u := url.URL{Scheme: "file", Path: path}
		return gitstore.Source{URL: u.String(), Wiki: true}, nil
	}
	return opt, src
}

func backup(t *testing.T, opt vault.Options) string {
	t.Helper()
	var output bytes.Buffer
	opt.Output = &output
	if err := vault.Execute(t.Context(), opt); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(output.String())
}

func TestRestoreOffline(t *testing.T) {
	opt, src := setup(t)
	name := "пример file.txt"
	body := "hello\r\nworld\x00"
	write(t, filepath.Join(src, name), body)
	git(t, src, "add", ".")
	git(t, src, "commit", "-m", "one")
	git(t, src, "tag", "v1")
	git(t, src, "branch", "another")
	want := git(t, src, "show-ref")
	a := backup(t, opt)
	repeat := backup(t, opt)
	var summary bytes.Buffer
	if err := Compare(t.Context(), a, repeat, &summary); err != nil || !strings.Contains(summary.String(), `"unchanged": 1`) {
		t.Fatalf("unchanged run: %s %v", summary.String(), err)
	}
	git(t, src, "branch", "-D", "another")
	b := backup(t, opt)
	var diff bytes.Buffer
	if err := Compare(t.Context(), a, b, &diff); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(diff.Bytes()) || !strings.Contains(diff.String(), "refs.json") {
		t.Fatal(diff.String())
	}
	for _, path := range []string{src, filepath.Join(opt.Vault, "cache"), strings.TrimSuffix(src, ".git") + ".wiki.git"} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_ALLOW_PROTOCOL", "")
	dst := filepath.Join(t.TempDir(), "проект с пробелами")
	if err := Run(t.Context(), a, "demo/project", dst); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(dst, "repository")
	if got := git(t, repo, "show-ref"); got != want {
		t.Fatalf("refs %s", got)
	}
	if git(t, repo, "symbolic-ref", "HEAD") != "refs/heads/topic" || git(t, repo, "remote") != "" {
		t.Fatal("HEAD or remote")
	}
	for file, value := range map[string]string{filepath.Join(repo, name): body, filepath.Join(dst, "wiki", "Home.md"): "Wiki"} {
		hash, _, err := gitstore.Digest(file)
		if err != nil || hash != fmt.Sprintf("%x", sha256.Sum256([]byte(value))) {
			t.Fatal("hash mismatch")
		}
	}
	html, err := os.ReadFile(filepath.Join(dst, "index.html"))
	if err != nil || bytes.Contains(html, []byte("<script>")) || !bytes.Contains(html, []byte("&lt;script&gt;")) {
		t.Fatal("unsafe or missing HTML")
	}
	marker := filepath.Join(dst, "local.txt")
	write(t, marker, "local changes")
	if err := Run(t.Context(), a, "demo/project", dst); err == nil {
		t.Fatal("overwrote destination")
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "local changes" {
		t.Fatal("failed restore modified the existing destination")
	}
	for _, file := range []string{"git.bundle", "wiki.bundle"} {
		t.Run(file, func(t *testing.T) {
			root := t.TempDir()
			copyRun := filepath.Join(root, "runs", filepath.Base(a))
			if err := os.CopyFS(root, os.DirFS(opt.Vault)); err != nil {
				t.Fatal(err)
			}
			if err := vault.Execute(t.Context(), vault.Options{Run: copyRun}); err != nil {
				t.Fatalf("copy failed verification before damage: %v", err)
			}
			write(t, filepath.Join(copyRun, "repos", "42", file), "damaged")
			assertRejectedBeforeWrite(t, copyRun)
		})
	}
}

func assertRejectedBeforeWrite(t *testing.T, run string) {
	t.Helper()
	dst := filepath.Join(t.TempDir(), "new")
	if err := Run(t.Context(), run, "demo/project", dst); err == nil {
		t.Fatal("accepted damaged archive")
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatal("created output before verification")
	}
}

func TestInvalidPathsAndDamage(t *testing.T) {
	opt, _ := setup(t)
	a := backup(t, opt)
	dir := t.TempDir()
	dst := filepath.Join(dir, "new")
	if err := Run(t.Context(), a, "demo/project", dst); err != nil {
		t.Fatal(err)
	}
	if git(t, filepath.Join(dst, "repository"), "branch", "--list") != "" {
		t.Fatal("unexpected branch")
	}
	for _, target := range []string{dir + "/../new", filepath.Join(opt.Vault, "new"), dir} {
		if Run(t.Context(), a, "demo/project", target) == nil {
			t.Fatal("unsafe output")
		}
	}
	if err := os.Symlink(dir, filepath.Join(dir, "link")); err == nil {
		if Run(t.Context(), a, "demo/project", filepath.Join(dir, "link", "out")) == nil {
			t.Fatal("followed symlink")
		}
	}
	write(t, filepath.Join(a, "manifest.json"), "{}")
	assertRejectedBeforeWrite(t, a)
}

func TestRestoreLFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("requires git-lfs to create backup fixture")
	}
	opt, src := setup(t)
	body := "offline payload"
	oid := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	rel := filepath.Join(".git", "lfs", "objects", oid[:2], oid[2:4], oid)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(src, rel)), 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, rel), body)
	pointer := fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", oid, len(body))
	write(t, filepath.Join(src, "large"), pointer)
	git(t, src, "add", "large")
	git(t, src, "commit", "-m", "LFS")
	path := backup(t, opt)
	for _, p := range []string{src, filepath.Join(opt.Vault, "cache")} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "restored")
	if err := Run(t.Context(), path, "demo/project", dst); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{rel, "large"} {
		got, _, err := gitstore.Digest(filepath.Join(dst, "repository", part))
		if err != nil || got != oid {
			t.Fatal("missing LFS payload")
		}
	}
	write(t, filepath.Join(opt.Vault, "objects", "sha256", oid[:2], oid), "corrupt")
	assertRejectedBeforeWrite(t, path)
}

func TestRejectGitSymlink(t *testing.T) {
	opt, src := setup(t)
	if err := os.Symlink("../escape", filepath.Join(src, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	git(t, src, "add", "link")
	git(t, src, "commit", "-m", "symlink")
	path := backup(t, opt)
	dst := filepath.Join(t.TempDir(), "restored")
	if err := Run(t.Context(), path, "demo/project", dst); err == nil {
		t.Fatal("restored symlink")
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatal("partial output")
	}
}

func TestCompareCoverage(t *testing.T) {
	opt, _ := setup(t)
	opt.Metadata = false
	opt.Extras = plan.Extras{Runs: 1, Bytes: 4096}
	opt.HTTP.Transport = transport{runsStatus: 200}
	a := backup(t, opt)
	for _, status := range []int{200, 403} {
		opt.HTTP.Transport = transport{runsStatus: status}
		b := backup(t, opt)
		var out bytes.Buffer
		if err := Compare(t.Context(), a, b, &out); err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result["extra_records_changed"] != false || result["coverage_changed"] != (status == 403) {
			t.Errorf("status %d: %s", status, out.String())
		}
	}
}

func TestRejectLinkedSnapshotFile(t *testing.T) {
	opt, _ := setup(t)
	run := backup(t, opt)
	path := filepath.Join(run, "repos", "42", "refs.json")
	original := filepath.Join(filepath.Dir(opt.Vault), "original.json")
	if err := os.Rename(path, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(original, path); err != nil {
		t.Skip("symlinks unavailable")
	}
	assertRejectedBeforeWrite(t, run)
}
