package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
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

func setup(t *testing.T) (Options, string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "source.git")
	git(t, dir, "init", "-b", "main", src)
	e := &plan.Entry{Repo: discovery.Repo{ID: 1, Name: "test/example"}, Sources: map[string][]string{"git": {"test"}}}
	p := plan.Plan{Version: 1, Counts: plan.Counts{Unique: 1}, Profiles: []plan.Account{{Login: "test", Mode: "public"}}, Repos: []*plan.Entry{e}}
	opt := Options{Plan: filepath.Join(dir, "plan.json"), Vault: filepath.Join(dir, "vault проба")}
	if err := gitstore.WriteJSON(opt.Plan, p); err != nil {
		t.Fatal(err)
	}
	opt.Resolve = func(context.Context, *plan.Entry, plan.Account) (gitstore.Source, error) {
		path := filepath.ToSlash(src)
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		u := url.URL{Scheme: "file", Path: path}
		return gitstore.Source{URL: u.String()}, nil
	}
	return opt, src
}

func execute(t *testing.T, opt Options, wantOK bool) string {
	t.Helper()
	var output bytes.Buffer
	opt.Output = &output
	err := Execute(t.Context(), opt)
	path := strings.TrimSpace(output.String())
	if (err == nil) != wantOK {
		b, _ := os.ReadFile(filepath.Join(path, "journal.jsonl"))
		t.Fatalf("error %v, journal %s", err, b)
	}
	return path
}

func TestIndependentRuns(t *testing.T) {
	opt, src := setup(t)
	git(t, src, "commit", "--allow-empty", "-m", "old")
	git(t, src, "branch", "removed")
	first := git(t, src, "show-ref")
	a := execute(t, opt, true)
	git(t, src, "commit", "--allow-empty", "--amend", "-m", "replaced")
	git(t, src, "branch", "-D", "removed")
	second := git(t, src, "show-ref")
	b := execute(t, opt, true)
	if a == b || first == second {
		t.Fatal("expected independent snapshots")
	}
	if err := os.RemoveAll(filepath.Join(opt.Vault, "cache")); err != nil {
		t.Fatal(err)
	}
	for path, refs := range map[string]string{a: first, b: second} {
		execute(t, Options{Run: path}, true)
		dst := filepath.Join(t.TempDir(), "restored")
		bundle := filepath.Join(path, "repos", "1", "git.bundle")
		git(t, src, "clone", "--mirror", bundle, dst)
		git(t, dst, "fsck", "--full")
		if got := git(t, dst, "show-ref"); got != refs {
			t.Fatalf("refs differ %s", got)
		}
		if err := os.WriteFile(bundle, []byte("corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
		execute(t, Options{Run: path}, false)
	}
}
func TestResumeEmptyAndWiki(t *testing.T) {
	opt, src := setup(t)
	resolve := opt.Resolve
	opt.Resolve = func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
		s, err := resolve(ctx, e, a)
		s.Wiki = true
		return s, err
	}
	path := execute(t, opt, false)
	if _, err := os.Stat(filepath.Join(path, "COMPLETE")); !os.IsNotExist(err) {
		t.Fatal("false COMPLETE")
	}
	wiki := strings.TrimSuffix(src, ".git") + ".wiki.git"
	git(t, src, "init", "-b", "main", wiki)
	git(t, wiki, "commit", "--allow-empty", "-m", "page")
	opt.Run = path
	execute(t, opt, true)
	var snap gitstore.Snapshot
	if read(filepath.Join(path, "repos", "1", "refs.json"), &snap) != nil || snap.Git.State != "empty" || snap.Wiki.State != "saved" {
		t.Fatal("wrong mirror states")
	}
	opt.Resolve = func(context.Context, *plan.Entry, plan.Account) (gitstore.Source, error) {
		t.Fatal("repeated work")
		return gitstore.Source{}, nil
	}
	execute(t, opt, true)
	if err := os.WriteFile(filepath.Join(path, "plan.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	execute(t, opt, false)
}
func TestCancelAndLock(t *testing.T) {
	opt, _ := setup(t)
	var buf bytes.Buffer
	opt.Output = &buf
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resolve := opt.Resolve
	opt.Resolve = func(context.Context, *plan.Entry, plan.Account) (gitstore.Source, error) {
		cancel()
		return gitstore.Source{}, context.Canceled
	}
	if !errors.Is(Execute(ctx, opt), context.Canceled) {
		t.Fatal("expected cancellation")
	}
	opt.Run = strings.TrimSpace(buf.String())
	opt.Resolve = resolve
	execute(t, Options{Run: opt.Run}, false)
	unlock, err := lock(filepath.Join(opt.Vault, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	execute(t, opt, false)
	unlock()
	execute(t, opt, true)
}

func TestHistoricalPointer(t *testing.T) {
	opt, src := setup(t)
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 9\n"
	if err := os.WriteFile(filepath.Join(src, "pointer"), []byte(pointer), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, src, "add", "pointer")
	git(t, src, "commit", "-m", "pointer")
	git(t, src, "rm", "pointer")
	git(t, src, "commit", "-m", "delete")
	path := execute(t, opt, false)
	b, err := os.ReadFile(filepath.Join(path, "journal.jsonl"))
	if err != nil || !strings.Contains(string(b), "LFS") {
		t.Fatalf("missing LFS result: %s", b)
	}
	if _, err := os.Stat(filepath.Join(path, "COMPLETE")); !os.IsNotExist(err) {
		t.Fatal("false COMPLETE")
	}
}

func TestResumePreservesSavedRepo(t *testing.T) {
	opt, src := setup(t)
	git(t, src, "commit", "--allow-empty", "-m", "old")
	sub := git(t, src, "rev-parse", "HEAD")
	git(t, src, "update-index", "--add", "--cacheinfo", "160000,"+sub+",dependency")
	git(t, src, "commit", "-m", "gitlink")
	var p plan.Plan
	if err := read(opt.Plan, &p); err != nil {
		t.Fatal(err)
	}
	e := *p.Repos[0]
	e.ID = 2
	e.Name = "test/second"
	p.Repos = append(p.Repos, &e)
	p.Unique = 2
	if err := gitstore.WriteJSON(opt.Plan, p); err != nil {
		t.Fatal(err)
	}
	resolve := opt.Resolve
	opt.Resolve = func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
		if e.ID == 2 {
			return gitstore.Source{}, errors.New("offline")
		}
		return resolve(ctx, e, a)
	}
	opt.Run = execute(t, opt, false)
	var snap gitstore.Snapshot
	if read(filepath.Join(opt.Run, "repos", "1", "refs.json"), &snap) != nil || snap.Modules["dependency"] != sub {
		t.Fatal("missing gitlink")
	}
	opt.Resolve = func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
		if e.ID == 1 {
			return gitstore.Source{}, errors.New("unexpected retry")
		}
		return resolve(ctx, e, a)
	}
	execute(t, opt, true)
	execute(t, Options{Run: opt.Run}, true)
}

func TestLocalLFS(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("requires git-lfs")
	}
	opt, src := setup(t)
	data := []byte("payload")
	oid := fmt.Sprintf("%x", sha256.Sum256(data))
	dir := filepath.Join(src, ".git", "lfs", "objects", oid[:2], oid[2:4])
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, oid), data, 0600); err != nil {
		t.Fatal(err)
	}
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:" + oid + "\nsize 7\n"
	if err := os.WriteFile(filepath.Join(src, "pointer"), []byte(pointer), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, src, "add", "pointer")
	git(t, src, "commit", "-m", "pointer")
	path := execute(t, opt, true)
	execute(t, Options{Run: path}, true)
	object := filepath.Join(opt.Vault, "objects", "sha256", oid[:2], oid)
	if err := os.WriteFile(object, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	execute(t, Options{Run: path}, false)
}

func TestPlanChangeDuringBackup(t *testing.T) {
	opt, _ := setup(t)
	resolve := opt.Resolve
	opt.Resolve = func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
		files, err := filepath.Glob(filepath.Join(opt.Vault, "runs", "*", "plan.json"))
		if err != nil || len(files) != 1 {
			return gitstore.Source{}, errors.New("fixture setup failed")
		}
		if err := os.WriteFile(files[0], []byte("{}"), 0600); err != nil {
			return gitstore.Source{}, err
		}
		return resolve(ctx, e, a)
	}
	var buf bytes.Buffer
	opt.Output = &buf
	err := Execute(t.Context(), opt)
	if err == nil || !strings.Contains(err.Error(), "plan changed") {
		t.Fatalf("expected changed plan error, got %v", err)
	}
	marker := filepath.Join(strings.TrimSpace(buf.String()), "COMPLETE")
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatal("false COMPLETE")
	}
}
