package main

import (
	"context"
	"os/exec"
	"path/filepath"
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
