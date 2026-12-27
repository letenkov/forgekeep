package gitstore

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var objectID = regexp.MustCompile("^[0-9a-f]{40}$")

// Restore uses local plumbing only. No checkout filters, remote or project hooks.
func Restore(ctx context.Context, dir, bundle string, m Mirror) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	r := repository{ctx: ctx, dir: dir}
	if _, err := r.git("init", "--template=", "--initial-branch=main"); err != nil {
		return err
	}
	if m.State == "empty" && m.Refs == "" && m.Head == "" {
		return nil
	}
	if m.State != "saved" {
		return errors.New("invalid Git snapshot")
	}
	if _, err := r.git("bundle", "verify", bundle); err != nil {
		return err
	}
	heads, err := r.git("bundle", "unbundle", bundle)
	if err != nil {
		return err
	}
	if err = r.restoreRefs(m, heads); err != nil {
		return err
	}
	if _, err = r.git("fsck", "--full"); err != nil {
		return err
	}
	if _, err = r.git("read-tree", "HEAD"); err != nil {
		return err
	}
	return r.materialize()
}

func (r repository) restoreRefs(m Mirror, heads string) error {
	var updates strings.Builder
	var head string
	for _, line := range strings.Split(strings.TrimSuffix(heads, "\n"), "\n") {
		hash, ref, ok := strings.Cut(line, " ")
		if !ok || !objectID.MatchString(hash) || strings.ContainsAny(ref, " \t\r\x00") {
			return errors.New("invalid bundle reference")
		}
		if ref == "HEAD" {
			head = hash
			continue
		}
		if !strings.HasPrefix(ref, "refs/") {
			return errors.New("unexpected bundle reference")
		}
		fmt.Fprintf(&updates, "create %s %s\n", ref, hash)
	}
	cmd := r.command("update-ref", "--stdin")
	cmd.Stdin = strings.NewReader(updates.String())
	if cmd.Run() != nil {
		return errors.New("cannot restore references")
	}
	if m.Head != "" {
		if !strings.HasPrefix(m.Head, "refs/heads/") {
			return errors.New("invalid symbolic HEAD")
		}
		if _, err := r.git("symbolic-ref", "HEAD", m.Head); err != nil {
			return err
		}
	} else if head != "" {
		if _, err := r.git("update-ref", "--no-deref", "HEAD", head); err != nil {
			return err
		}
	}
	refs, err := r.git("for-each-ref", "--format=%(objectname) %(refname)")
	if err != nil || refs != m.Refs {
		return errors.New("restored refs differ")
	}
	got, err := r.git("rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(got) != head {
		return errors.New("restored HEAD differs")
	}
	return nil
}

// Interpret only regular files, executable files and empty gitlink directories.
func workPath(name string) (string, error) {
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(part, ".git") || strings.ContainsAny(part, "\\:") || strings.TrimRight(part, ". ") != part {
			return "", errors.New("unsafe tree path")
		}
	}
	return filepath.Localize(name)
}

func (r repository) materialize() error {
	tree, err := r.git("ls-tree", "-rz", "HEAD")
	if err != nil {
		return err
	}
	cmd := r.command("cat-file", "--batch")
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	reader := bufio.NewReader(output)
	for _, line := range strings.Split(tree, "\x00") {
		if line == "" {
			continue
		}
		meta, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || !objectID.MatchString(fields[2]) {
			return errors.New("invalid tree")
		}
		local, err := workPath(name)
		if err != nil {
			return err
		}
		path := filepath.Join(r.dir, local)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		switch fields[0] {
		case "160000":
			if err = os.Mkdir(path, 0700); err != nil {
				return err
			}
			continue
		case "100755":
			mode = 0700
		case "100644":
		default:
			return errors.New("symlink or unsupported Git entry")
		}
		if _, err = fmt.Fprintln(input, fields[2]); err != nil {
			return err
		}
		header, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		raw, ok := strings.CutPrefix(strings.TrimSuffix(header, "\n"), fields[2]+" blob ")
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || !ok || n < 0 {
			return errors.New("invalid blob header")
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		_, err = io.CopyN(f, reader, n)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if b, err := reader.ReadByte(); err != nil || b != '\n' {
			return errors.New("truncated blob")
		}
	}
	input.Close()
	if cmd.Wait() != nil {
		return errors.New("cannot read Git blobs")
	}
	return nil
}

func copyPayload(src, dst, oid string, size int64, mode os.FileMode) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	err = Atomic(dst, func(w io.Writer) error {
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), f)
		if err != nil {
			return err
		}
		if n != size || hex.EncodeToString(h.Sum(nil)) != oid {
			return errors.New("LFS payload changed")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}

func RestoreLFS(dir, objects string, index map[string]int64) error {
	cache := filepath.Join(dir, ".git", "lfs", "objects")
	for oid, size := range index {
		if !oidPattern.MatchString(oid) {
			return errors.New("invalid LFS object")
		}
		dst := filepath.Join(cache, oid[:2], oid[2:4], oid)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := copyPayload(filepath.Join(objects, oid[:2], oid), dst, oid, size, 0600); err != nil {
			return err
		}
	}
	return filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == filepath.Join(dir, ".git") {
				return filepath.SkipDir
			}
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return errors.New("unsafe LFS path")
		}
		if st.Size() > 1024 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		ptr := map[string]int64{}
		if err := parsePointer(string(data), ptr); err != nil {
			return err
		}
		for oid, size := range ptr {
			if n, ok := index[oid]; !ok || size != n {
				return errors.New("missing LFS object")
			}
			return copyPayload(filepath.Join(cache, oid[:2], oid[2:4], oid), path, oid, size, st.Mode().Perm())
		}
		return nil
	})
}
