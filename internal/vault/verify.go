package vault

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/letenkov/forgekeep/internal/export"
	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

type receipt struct {
	ID      int64             `json:"id"`
	Profile string            `json:"profile"`
	Files   map[string]string `json:"files"`
}
type manifest struct {
	Extra   map[string]string `json:"extra_files,omitempty"`
	Version int               `json:"version"`
	Plan    string            `json:"plan_sha256"`
	Repos   []receipt         `json:"repositories"`
}

func read(path string, v any) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("missing or unsafe file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
func dirOK(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir()
}
func (v *run) repo(id int64) string { return filepath.Join(v.path, "repos", strconv.FormatInt(id, 10)) }

func (v *run) inspect(dir string, id int64) (receipt, error) {
	result := receipt{ID: id, Files: map[string]string{}}
	var snap gitstore.Snapshot
	if !dirOK(dir) || read(filepath.Join(dir, "refs.json"), &snap) != nil {
		return result, errors.New("missing snapshot")
	}
	files := []string{"refs.json"}
	for name, m := range map[string]gitstore.Mirror{"git": snap.Git, "wiki": snap.Wiki} {
		switch {
		case m.State == "saved" && m.Refs != "":
			files = append(files, name+".bundle")
		case m.State == "empty" && m.Refs == "":
		case name == "wiki" && m.State == "excluded":
		default:
			return result, errors.New("incomplete mirror")
		}
	}
	for _, file := range files {
		hash, n, err := gitstore.Digest(filepath.Join(dir, file))
		if err != nil || n == 0 {
			return result, errors.New("invalid artifact")
		}
		result.Files[file] = hash
	}
	if len(snap.LFS) > 0 && (!dirOK(filepath.Join(v.root, "objects")) || !dirOK(v.objects())) {
		return result, errors.New("unsafe LFS store")
	}
	if v.plan.Metadata {
		if !dirOK(filepath.Join(v.root, "objects")) || !dirOK(v.objects()) {
			return result, errors.New("unsafe object store")
		}
		extra, err := export.Verify(filepath.Join(dir, "metadata"), v.objects())
		if err != nil {
			return result, err
		}
		maps.Copy(result.Files, extra)
	}
	return result, gitstore.ValidateLFS(v.objects(), snap.LFS)
}

func (v *run) check(e *plan.Entry) (receipt, error) {
	dir := v.repo(e.ID)
	got, err := v.inspect(dir, e.ID)
	if err != nil {
		return got, err
	}
	var expected receipt
	if read(filepath.Join(dir, "repo.json"), &expected) != nil || expected.ID != e.ID || !maps.Equal(expected.Files, got.Files) {
		return got, errors.New("repository checksum mismatch")
	}
	if expected.Profile != e.Sources["git"][0] {
		return got, errors.New("profile mismatch")
	}
	return expected, nil
}
func (v *run) summary() ([]byte, []byte, error) {
	m := manifest{Version: 1, Plan: v.hash, Repos: []receipt{}}
	var sums bytes.Buffer
	fmt.Fprintf(&sums, "%s  plan.json\n", v.hash)
	if !dirOK(filepath.Join(v.path, "repos")) {
		return nil, nil, errors.New("missing repo directory")
	}
	for _, e := range v.plan.Repos {
		item, err := v.check(e)
		if err != nil {
			return nil, nil, fmt.Errorf("repository %d: %w", e.ID, err)
		}
		m.Repos = append(m.Repos, item)
		files := []string{"repo.json", "refs.json", "git.bundle", "wiki.bundle"}
		for _, name := range slices.Sorted(maps.Keys(item.Files)) {
			if strings.HasPrefix(name, "metadata/") {
				files = append(files, name)
			}
		}
		for _, file := range files {
			hash, ok := item.Files[file]
			if file == "repo.json" {
				hash, _, err = gitstore.Digest(filepath.Join(v.repo(e.ID), file))
				if err != nil {
					return nil, nil, err
				}
			} else if !ok {
				continue
			}
			fmt.Fprintf(&sums, "%s  repos/%d/%s\n", hash, e.ID, file)
		}
	}
	if v.plan.Extras != nil {
		extra, err := v.checkExtras()
		if err != nil {
			return nil, nil, err
		}
		m.Extra = extra
		for _, file := range slices.Sorted(maps.Keys(extra)) {
			fmt.Fprintf(&sums, "%s  %s\n", extra[file], file)
		}
	}
	data, err := json.Marshal(m)
	return data, sums.Bytes(), err
}
func put(path string, b []byte) error {
	return gitstore.Atomic(path, func(w io.Writer) error { _, err := w.Write(b); return err })
}
func (v *run) finish(ctx context.Context, verify bool) error {
	data, sums, err := v.summary()
	if err != nil {
		return err
	}
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"manifest.json", data}, {"checksums.sha256", sums},
	} {
		path := filepath.Join(v.path, item.name)
		if !verify {
			if err := put(path, item.data); err != nil {
				return err
			}
		}
		if !same(path, item.data) {
			return errors.New("invalid " + item.name)
		}
	}
	var marker strings.Builder
	for _, name := range []string{"manifest.json", "checksums.sha256"} {
		hash, _, err := gitstore.Digest(filepath.Join(v.path, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(&marker, "%s  %s\n", hash, name)
	}
	// A long download may outlive edits to the run directory.
	current, _, err := gitstore.Digest(filepath.Join(v.path, "plan.json"))
	if err != nil || current != v.hash || !same(filepath.Join(v.path, "plan.sha256"), []byte(v.hash)) {
		return errors.New("plan changed during run")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	path := filepath.Join(v.path, "COMPLETE")
	if !verify {
		return put(path, []byte(marker.String()))
	}
	if !same(path, []byte(marker.String())) {
		return errors.New("missing or invalid COMPLETE")
	}
	return nil
}
func same(path string, want []byte) bool {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(want)) {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && bytes.Equal(b, want)
}
