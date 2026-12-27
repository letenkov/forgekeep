package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestMirrorAndRestore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "repo.git")
	restored := filepath.Join(dir, "restored")
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", src},
		{"-C", src, "-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "fixture"},
		{"-C", src, "branch", "second"},
		{"-C", src, "-c", "tag.gpgSign=false", "tag", "v1"},
	} {
		if err := git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := mirror(src, dst); err != nil {
		t.Fatal(err)
	}
	if mirror(src, dst) == nil {
		t.Fatal("overwrote a snapshot")
	}
	if err := git(ctx, "clone", "--mirror", "--no-local", dst, restored); err != nil {
		t.Fatal(err)
	}
	refs := func(path string) string {
		t.Helper()
		out, err := exec.Command("git", "-C", path, "show-ref").Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if refs(src) != refs(restored) {
		t.Fatal("ref mismatch")
	}
}

func TestSnapshotRejectsAmbiguousInventory(t *testing.T) {
	for _, second := range []string{`{"id":1,"full_name":"a/other"}`, `{"id":2,"full_name":"A/Project"}`} {
		dir := t.TempDir()
		input := filepath.Join(dir, "input")
		out := filepath.Join(dir, "out")
		raw := `{"schema":1,"accounts":[{}],"repositories":[{"id":1,"full_name":"a/project"},` + second + `]}`
		if err := os.WriteFile(input, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		// An existing target keeps the fixture offline even before validation.
		if err := os.Mkdir(out, 0700); err != nil {
			t.Fatal(err)
		}
		err := snapshot([]string{input, out, "a/project"}, io.Discard)
		if err == nil || err.Error() != "ambiguous inventory" {
			t.Fatalf("expected early rejection, got %v", err)
		}
	}
}

func TestSnapshotEnvironment(t *testing.T) {
	env := snapshotEnv([]string{"PATH=/bin", "HOME=/home", "GITHUB_TOKEN=x", "GH_TOKEN=x", "FORGEKEEP_TOKEN_SAMPLE=x",
		"GIT_TERMINAL_PROMPT=1", "GIT_LFS_SKIP_SMUDGE=0", "FORGEKEEP_SELECTED=x"})
	want := []string{"GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1", "PATH=/bin", "HOME=/home"}
	if !slices.Equal(env, want) {
		t.Fatal("unexpected snapshot environment")
	}
}
