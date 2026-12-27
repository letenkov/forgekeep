package gitstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestCredentialIsolation(t *testing.T) {
	t.Setenv("UNRELATED_TOKEN", "must-not-pass")
	r := repository{ctx: t.Context(), dir: t.TempDir(), source: Source{URL: "https://github.com/demo/project.git", Token: "selected-fixture"}}
	for _, host := range []string{"github.com", "example.invalid"} {
		cmd := r.gitCommand(true, "credential", "fill")
		if strings.Contains(strings.Join(cmd.Args, " "), "selected-fixture") || strings.Contains(strings.Join(cmd.Env, " "), "must-not-pass") {
			t.Fatal("credential isolation failed")
		}
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		b, err := cmd.Output()
		if host == "github.com" {
			if err != nil || !strings.Contains(string(b), "password=selected-fixture") {
				t.Fatal("helper failed")
			}
		} else if err == nil || len(b) > 0 {
			t.Fatal("unexpected credential")
		}
	}
}

func TestAtomicNoSpace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "COMPLETE")
	err := Atomic(path, func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return syscall.ENOSPC
	})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("partial output published")
	}
}

func TestLFSIntegrity(t *testing.T) {
	dir := t.TempDir()
	data := []byte("payload")
	oid := fmt.Sprintf("%x", sha256.Sum256(data))
	index := map[string]int64{}
	if err := parsePointer("version https://git-lfs.github.com/spec/v1\noid sha256:"+oid+"\nsize 7\n", index); err != nil || index[oid] != 7 {
		t.Fatal("pointer")
	}
	src := filepath.Join(dir, "input")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := storeObject(dir, src, oid, 7); err != nil {
		t.Fatal(err)
	}
	if err := ValidateLFS(dir, index); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, oid[:2], oid)
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if ValidateLFS(dir, index) == nil || storeObject(dir, path, oid, 7) == nil {
		t.Fatal("accepted corrupt LFS object")
	}
}

func TestMissingGitLFS(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := repository{ctx: t.Context(), dir: dir}
	if _, err = r.git("init", "--template="); err != nil {
		t.Fatal(err)
	}
	ptr := "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat("a", 64) + "\nsize 12\n"
	if err = os.WriteFile(filepath.Join(dir, "asset"), []byte(ptr), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = r.git("add", "asset"); err != nil {
		t.Fatal(err)
	}
	if _, err = r.git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-m", "fixture"); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nfor arg do if [ \"$arg\" = lfs ]; then exit 1; fi; done\nexec \"" + git + "\" \"$@\"\n"
	if err = os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := r.lfs(t.TempDir(), map[string]int64{}); err == nil || err.Error() != "Git LFS required" {
		t.Fatalf("expected LFS error: %v", err)
	}
}

func TestLocalCommandsOmitCredentials(t *testing.T) {
	r := repository{ctx: t.Context(), dir: t.TempDir(), source: Source{URL: "https://github.com/demo/project.git", Token: "selected-fixture"}}
	for _, args := range [][]string{{"fsck", "--full"}, {"cat-file", "--batch"}, {"lfs", "version"}, {"bundle", "verify", "archive"}} {
		cmd := r.command(args...)
		if strings.Contains(strings.Join(cmd.Env, " "), "selected-fixture") {
			t.Errorf("%s inherited the selected credential", args[0])
		}
	}
}

func TestTransferCredentialScope(t *testing.T) {
	for _, source := range []string{"file:///fixture.git", "https://example.invalid/fixture.git", ""} {
		r := repository{ctx: t.Context(), dir: t.TempDir(), source: Source{URL: source, Token: "selected-fixture"}}
		cmd := r.gitCommand(true, "fetch", "origin")
		if strings.Contains(strings.Join(cmd.Env, " "), "selected-fixture") {
			t.Fatal("unexpected transfer credential")
		}
	}
}
