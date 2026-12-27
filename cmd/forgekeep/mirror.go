package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var fullName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]+$`)

func git(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	cmd.Stdin = nil
	return cmd.Run()
}

func mirror(source, dest string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	clone := filepath.Join(tmp, "repo.git")
	if git(ctx, "clone", "--mirror", "--no-local", "--", source, clone) != nil {
		return fmt.Errorf("clone failed")
	}
	if git(ctx, "-C", clone, "fsck", "--full") != nil {
		return fmt.Errorf("fsck failed")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return fmt.Errorf("destination exists or inaccessible")
	}
	return os.Rename(clone, dest)
}

func snapshot(args []string, w io.Writer) error {
	if len(args) != 2 && len(args) != 3 {
		return fmt.Errorf("usage: forgekeep snapshot INVENTORY NEW_DIR [OWNER/REPO]")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var r report
	if json.Unmarshal(data, &r) != nil || r.Schema != 1 || len(r.Accounts) == 0 {
		return fmt.Errorf("invalid inventory")
	}
	for _, a := range r.Accounts {
		if len(a.Errors) > 0 {
			return fmt.Errorf("resolve inventory errors first")
		}
	}
	selected := []*repository{}
	for _, repo := range r.Repos {
		if repo == nil || repo.ID <= 0 || !fullName.MatchString(repo.Name) || strings.HasSuffix(repo.Name, "/.") || strings.HasSuffix(repo.Name, "/..") {
			return fmt.Errorf("invalid repository")
		}
		if len(args) == 2 || args[2] == repo.Name {
			selected = append(selected, repo)
		}
	}
	if len(selected) == 0 {
		return fmt.Errorf("no matching repository")
	}
	root := args[1]
	if err := os.Mkdir(root, 0700); err != nil {
		return err
	}
	manifest, err := os.OpenFile(filepath.Join(root, "git.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer manifest.Close()
	enc := json.NewEncoder(manifest)
	failed := 0
	for _, repo := range selected {
		name := strconv.FormatInt(repo.ID, 10) + ".git"
		state := "verified_git"
		err := mirror("https://github.com/"+repo.Name+".git", filepath.Join(root, name))
		if err != nil {
			failed++
			state = "failed"
			fmt.Fprintln(w, repo.Name, err)
		}
		if err := enc.Encode(map[string]any{"repository": repo, "path": name, "status": state}); err != nil {
			return err
		}
		if err := manifest.Sync(); err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d Git mirrors failed", failed, len(selected))
	}
	return os.WriteFile(filepath.Join(root, "GIT_COMPLETE"), []byte(strconv.Itoa(len(selected))+"\n"), 0600)
}
