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

	"github.com/letenkov/forgekeep/internal/gitstore"
)

var fullName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]+$`)

func snapshotEnv(env []string) []string {
	result := []string{"GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1"}
	for _, entry := range env {
		key, _, _ := strings.Cut(strings.ToUpper(entry), "=")
		switch key {
		case "GH_TOKEN", "GITHUB_TOKEN", "GIT_TERMINAL_PROMPT", "GIT_LFS_SKIP_SMUDGE", "FORGEKEEP_SELECTED":
			continue
		}
		if !strings.HasPrefix(key, "FORGEKEEP_TOKEN_") {
			result = append(result, entry)
		}
	}
	return result
}

func git(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = snapshotEnv(os.Environ())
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
	ids := map[int64]bool{}
	names := map[string]bool{}
	for _, repo := range r.Repos {
		if repo == nil || repo.ID <= 0 || !fullName.MatchString(repo.Name) || strings.HasSuffix(repo.Name, "/.") || strings.HasSuffix(repo.Name, "/..") {
			return fmt.Errorf("invalid repository")
		}
		key := strings.ToLower(repo.Name)
		if ids[repo.ID] || names[key] {
			return fmt.Errorf("ambiguous inventory")
		}
		ids[repo.ID], names[key] = true, true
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
	return gitstore.Atomic(filepath.Join(root, "GIT_COMPLETE"), func(out io.Writer) error {
		_, err := fmt.Fprintln(out, len(selected))
		return err
	})
}
