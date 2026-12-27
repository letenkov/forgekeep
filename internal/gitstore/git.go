// Package gitstore creates self-contained snapshots from disposable bare mirrors.
package gitstore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Source struct {
	URL, Token string
	Wiki       bool
}
type Mirror struct {
	State string `json:"state"`
	Head  string `json:"head"`
	Refs  string `json:"refs"`
}
type Snapshot struct {
	Git     Mirror            `json:"git"`
	Wiki    Mirror            `json:"wiki"`
	Modules map[string]string `json:"submodules"`
	LFS     map[string]int64  `json:"lfs"`
}

// Git appends the operation name. Never persist credentials, even on "store".
const helper = `!f() {
 test "$1" = get || exit 0
 while IFS= read -r line && test -n "$line"; do
 case "$line" in
 protocol=*) protocol=${line#protocol=} ;;
 host=*) host=${line#host=} ;;
 esac
 done
 test "$protocol" = https && test "$host" = github.com && test -n "$FORGEKEEP_SELECTED" || exit 1
 printf 'username=x-access-token\npassword=%s\n' "$FORGEKEEP_SELECTED"
}; f`

type repository struct {
	ctx    context.Context
	dir    string
	source Source
}

func (r repository) command(args ...string) *exec.Cmd {
	return r.gitCommand(false, args...)
}

// Only source transfers may use a credential or enable a remote protocol.
func (r repository) gitCommand(transfer bool, args ...string) *exec.Cmd {
	opts := []string{"-c", "credential.helper=",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "http.followRedirects=false",
		"-c", "protocol.allow=never",
		"-c", "fetch.fsckObjects=true", "-c", "gc.auto=0"}
	githubTransfer := transfer && strings.HasPrefix(r.source.URL, "https://github.com/")
	if githubTransfer {
		opts = append(opts, "-c", "protocol.https.allow=always", "-c", "credential.helper="+helper)
	}
	if r.source.URL == "" {
		opts = append(opts, "-c", "protocol.https.allow=never",
			"-c", "core.protectHFS=true", "-c", "core.protectNTFS=true")
	}
	if transfer && strings.HasPrefix(r.source.URL, "file://") {
		opts = append(opts, "-c", "protocol.file.allow=always")
	}
	cmd := exec.CommandContext(r.ctx, "git", append(opts, args...)...)
	cmd.Dir = r.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_ATTR_NOSYSTEM=1", "LC_ALL=C"}
	if githubTransfer && r.source.Token != "" {
		cmd.Env = append(cmd.Env, "FORGEKEEP_SELECTED="+r.source.Token)
	}
	if root := os.Getenv("SystemRoot"); root != "" {
		cmd.Env = append(cmd.Env, "SystemRoot="+root)
	}
	return cmd
}

func (r repository) git(args ...string) (string, error) {
	return gitOutput(r.command(args...), args[0])
}

func (r repository) transfer(args ...string) (string, error) {
	return gitOutput(r.gitCommand(true, args...), args[0])
}

func gitOutput(cmd *exec.Cmd, operation string) (string, error) {
	b, err := cmd.Output()
	if err != nil {
		return "", errors.New("git " + operation + " failed")
	}
	return string(b), nil
}

func (r repository) update(dest string) (Mirror, error) {
	var m Mirror
	if err := os.MkdirAll(r.dir, 0700); err != nil {
		return m, err
	}
	if st, err := os.Lstat(r.dir); err != nil || !st.IsDir() {
		return m, errors.New("unsafe mirror")
	}
	if _, err := r.git("init", "--bare", "--template="); err != nil {
		return m, err
	}
	if _, err := r.git("config", "remote.origin.url", r.source.URL); err != nil {
		return m, err
	}
	if _, err := r.git("config", "remote.origin.fetch", "+refs/*:refs/*"); err != nil {
		return m, err
	}
	if _, err := r.transfer("fetch", "--prune", "--force", "--no-recurse-submodules", "origin"); err != nil {
		return m, err
	}
	head, err := r.transfer("ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return m, err
	}
	refs, err := r.git("for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil {
		return m, err
	}
	m.Refs = refs
	if refs == "" && head == "" {
		m.State = "empty"
		return m, nil
	}
	if strings.HasPrefix(head, "ref: ") {
		m.Head, _, _ = strings.Cut(strings.TrimPrefix(head, "ref: "), "\t")
		if _, err := r.git("symbolic-ref", "HEAD", m.Head); err != nil {
			return m, err
		}
	} else if head != "" {
		hash, _, _ := strings.Cut(head, "\t")
		if _, err := r.git("update-ref", "--no-deref", "HEAD", hash); err != nil {
			return m, err
		}
	} else {
		return m, errors.New("unresolved HEAD")
	}
	hash, err := r.git("rev-parse", "--verify", "HEAD")
	if err != nil || !strings.Contains(head, strings.TrimSpace(hash)+"\tHEAD\n") {
		return m, errors.New("HEAD changed")
	}
	if _, err := r.git("fsck", "--full"); err != nil {
		return m, err
	}
	if _, err := r.git("bundle", "create", dest, "--all"); err != nil {
		return m, err
	}
	m.State = "saved"
	return m, nil
}

func Capture(ctx context.Context, s Source, cache, dest, objects string) error {
	if st, err := os.Lstat(cache); !os.IsNotExist(err) && (err != nil || !st.IsDir()) {
		return errors.New("unsafe cache")
	}
	r := repository{ctx: ctx, dir: filepath.Join(cache, "mirror.git"), source: s}
	snap := Snapshot{Wiki: Mirror{State: "excluded"}, Modules: map[string]string{}, LFS: map[string]int64{}}
	var err error
	snap.Git, err = r.update(filepath.Join(dest, "git.bundle"))
	if err != nil {
		return err
	}
	if snap.Git.State == "saved" {
		tree, err := r.git("ls-tree", "-rz", "HEAD")
		if err != nil {
			return err
		}
		for _, line := range strings.Split(tree, "\x00") {
			if strings.HasPrefix(line, "160000 commit ") {
				sha, path, _ := strings.Cut(strings.TrimPrefix(line, "160000 commit "), "\t")
				snap.Modules[path] = sha
			}
		}
		if err := r.lfs(objects, snap.LFS); err != nil {
			return err
		}
	}
	if s.Wiki {
		r.dir = filepath.Join(cache, "wiki.git")
		r.source.URL = strings.TrimSuffix(s.URL, ".git") + ".wiki.git"
		snap.Wiki, err = r.update(filepath.Join(dest, "wiki.bundle"))
		if err != nil {
			return errors.New("wiki unavailable")
		}
	}
	return WriteJSON(filepath.Join(dest, "refs.json"), snap)
}

func WriteJSON(path string, value any) error {
	return Atomic(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(value) })
}

func Atomic(path string, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
