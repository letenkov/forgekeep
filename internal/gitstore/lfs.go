package gitstore

import (
	"bufio"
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

var oidPattern = regexp.MustCompile("^[0-9a-f]{64}$")

func parsePointer(blob string, index map[string]int64) error {
	lines := strings.Split(strings.TrimSpace(blob), "\n")
	if lines[0] != "version https://git-lfs.github.com/spec/v1" && lines[0] != "version https://hawser.github.com/spec/v1" {
		return nil
	}
	var oid, size string
	for _, line := range lines[1:] {
		if strings.HasPrefix(line, "oid sha256:") {
			oid = strings.TrimSpace(line[11:])
		}
		if strings.HasPrefix(line, "size ") {
			size = strings.TrimSpace(line[5:])
		}
	}
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil || n < 0 || !oidPattern.MatchString(oid) {
		return errors.New("invalid LFS pointer")
	}
	if old, ok := index[oid]; ok && old != n {
		return errors.New("conflicting LFS sizes")
	}
	index[oid] = n
	return nil
}

// Inspect all reachable small blobs, including files deleted before HEAD.
// Only object IDs and one small blob at a time are read into memory.
func (r repository) pointers(index map[string]int64) error {
	rev := r.command("rev-list", "--objects", "--all", "--no-object-names", "--filter=blob:limit=1025")
	check := r.command("cat-file", "--batch-check")
	read := r.command("cat-file", "--batch")
	ids, err := rev.StdoutPipe()
	if err != nil {
		return err
	}
	check.Stdin = ids
	info, err := check.StdoutPipe()
	if err != nil {
		return err
	}
	input, err := read.StdinPipe()
	if err != nil {
		return err
	}
	blobs, err := read.StdoutPipe()
	if err != nil {
		return err
	}
	if err = read.Start(); err != nil {
		return err
	}
	defer func() {
		if read.ProcessState == nil {
			read.Process.Kill()
			read.Wait()
		}
	}()
	if err = check.Start(); err != nil {
		return err
	}
	defer func() {
		if check.ProcessState == nil {
			check.Process.Kill()
			check.Wait()
		}
	}()
	if err = rev.Start(); err != nil {
		return err
	}
	defer func() {
		if rev.ProcessState == nil {
			rev.Process.Kill()
			rev.Wait()
		}
	}()
	scan := bufio.NewScanner(info)
	reader := bufio.NewReader(blobs)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) != 3 {
			return errors.New("missing Git object")
		}
		if fields[1] != "blob" {
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 || size > 1024 {
			return errors.New("invalid blob size")
		}
		if _, err := fmt.Fprintln(input, fields[0]); err != nil {
			return err
		}
		header, err := reader.ReadString('\n')
		if err != nil || header != scan.Text()+"\n" {
			return errors.New("invalid Git object")
		}
		data := make([]byte, size+1)
		if _, err := io.ReadFull(reader, data); err != nil {
			return err
		}
		if err := parsePointer(string(data[:size]), index); err != nil {
			return err
		}
	}
	input.Close()
	if scan.Err() != nil || rev.Wait() != nil || check.Wait() != nil || read.Wait() != nil {
		return errors.New("object scan failed")
	}
	return nil
}

func (r repository) lfs(objects string, index map[string]int64) error {
	if err := r.pointers(index); err != nil {
		return err
	}
	if len(index) == 0 {
		return nil
	}
	if _, err := r.git("lfs", "version"); err != nil {
		return errors.New("Git LFS required")
	}
	// Pin the endpoint even if the repository provides .lfsconfig.
	endpoint := r.source.URL + "/info/lfs"
	if strings.HasPrefix(r.source.URL, "file://") {
		endpoint = r.source.URL
	}
	if _, err := r.transfer("-c", "lfs.url="+endpoint, "-c", "remote.origin.lfsurl="+endpoint,
		"-c", "lfs.basictransfersonly=true", "lfs", "fetch", "--all", "origin"); err != nil {
		return errors.New("LFS fetch failed")
	}
	for oid, size := range index {
		src := filepath.Join(r.dir, "lfs", "objects", oid[:2], oid[2:4], oid)
		if err := storeObject(objects, src, oid, size); err != nil {
			return err
		}
	}
	return nil
}

func storeObject(root, src, oid string, size int64) error {
	dir := filepath.Join(root, oid[:2])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return errors.New("unsafe LFS directory")
	}
	f, err := os.Open(src)
	if err != nil {
		return errors.New("missing LFS object")
	}
	defer f.Close()
	return Atomic(filepath.Join(dir, oid), func(w io.Writer) error {
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), f)
		if err != nil {
			return err
		}
		if n != size || hex.EncodeToString(h.Sum(nil)) != oid {
			return errors.New("invalid LFS object")
		}
		return nil
	})
}

func ValidateLFS(root string, index map[string]int64) error {
	for oid, size := range index {
		if !oidPattern.MatchString(oid) {
			return errors.New("invalid LFS OID")
		}
		if st, err := os.Lstat(filepath.Join(root, oid[:2])); err != nil || !st.IsDir() {
			return errors.New("unsafe LFS directory")
		}
		path := filepath.Join(root, oid[:2], oid)
		hash, n, err := Digest(path)
		if err != nil || hash != oid || n != size {
			return errors.New("corrupt LFS object")
		}
	}
	return nil
}

func Digest(path string) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, errors.New("missing or unsafe file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
