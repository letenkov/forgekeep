// Package restore consumes verified local snapshots without network access.
package restore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
	"github.com/letenkov/forgekeep/internal/vault"
)

type archive struct {
	path, root string
	plan       plan.Plan
}

func checkedPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("missing path")
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return "", errors.New("parent traversal is not allowed")
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// macOS exposes temporary files via these standard system aliases.
	if runtime.GOOS == "darwin" && (strings.HasPrefix(abs, "/var/") || strings.HasPrefix(abs, "/tmp/")) {
		abs = "/private" + abs
	}
	for part := abs; ; part = filepath.Dir(part) {
		info, err := os.Lstat(part)
		if err != nil || !info.IsDir() {
			return "", errors.New("missing directory or symlink in path")
		}
		if part == filepath.Dir(part) {
			break
		}
	}
	return abs, nil
}

func open(ctx context.Context, path string) (archive, error) {
	var a archive
	abs, err := checkedPath(path)
	if err != nil {
		return a, err
	}
	if err = vault.Execute(ctx, vault.Options{Run: abs}); err != nil {
		return a, err
	}
	a.path = abs
	a.root = filepath.Dir(filepath.Dir(abs))
	b, err := os.ReadFile(filepath.Join(abs, "plan.json"))
	if err != nil {
		return a, err
	}
	err = json.Unmarshal(b, &a.plan)
	return a, err
}

func (a archive) dir(id int64) string {
	return filepath.Join(a.path, "repos", strconv.FormatInt(id, 10))
}

func (a archive) find(name string) (*plan.Entry, error) {
	var selected *plan.Entry
	for _, e := range a.plan.Repos {
		if strings.EqualFold(name, e.Name) {
			if selected != nil {
				return nil, errors.New("ambiguous repository name")
			}
			selected = e
		}
	}
	if selected == nil {
		return nil, errors.New("repository not in snapshot")
	}
	return selected, nil
}

func destination(path, root string) (string, error) {
	parent, name := filepath.Split(path)
	if parent == "" {
		parent = "."
	}
	if !filepath.IsLocal(name) || name == "." || name == ".." {
		return "", errors.New("invalid target")
	}
	parent, err := checkedPath(parent)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(parent, name)
	rel, err := filepath.Rel(root, dst)
	if err == nil && filepath.IsLocal(rel) {
		return "", errors.New("target inside vault")
	}
	// Case-insensitive volumes may expose the vault under a second spelling.
	vaultInfo, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	for p := parent; ; p = filepath.Dir(p) {
		st, err := os.Stat(p)
		if err != nil || os.SameFile(st, vaultInfo) {
			return "", errors.New("unsafe destination")
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return dst, nil
}

func Run(ctx context.Context, path, name, to string) error {
	a, err := open(ctx, path)
	if err != nil {
		return err
	}
	e, err := a.find(name)
	if err != nil {
		return err
	}
	dst, err := destination(to, a.root)
	if err != nil {
		return err
	}
	dir := a.dir(e.ID)
	b, err := os.ReadFile(filepath.Join(dir, "refs.json"))
	if err != nil {
		return err
	}
	var snap gitstore.Snapshot
	if err = json.Unmarshal(b, &snap); err != nil {
		return err
	}
	if err = os.Mkdir(dst, 0700); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(dst)
		}
	}()
	repo := filepath.Join(dst, "repository")
	if err = gitstore.Restore(ctx, repo, filepath.Join(dir, "git.bundle"), snap.Git); err != nil {
		return err
	}
	objects := filepath.Join(a.root, "objects", "sha256")
	if err = gitstore.RestoreLFS(repo, objects, snap.LFS); err != nil {
		return err
	}
	if snap.Wiki.State != "excluded" {
		if err = gitstore.Restore(ctx, filepath.Join(dst, "wiki"), filepath.Join(dir, "wiki.bundle"), snap.Wiki); err != nil {
			return err
		}
	}
	if err = a.index(ctx, dst, e); err != nil {
		return err
	}
	complete = true
	return nil
}
