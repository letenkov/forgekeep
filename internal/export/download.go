package export

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Never forward authentication, cookies or referrers to a signed storage URL.
func (s *session) fetch(endpoint, auth, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(s.ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, err
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("Accept", accept)
	client := *s.HTTP
	client.Jar = nil
	client.Timeout = 30 * time.Minute
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		host := strings.ToLower(r.URL.Hostname())
		allowed := strings.HasSuffix(host, ".githubusercontent.com") || strings.HasSuffix(host, ".blob.core.windows.net") ||
			host == "github.com" || host == "ghcr.io"
		if !allowed || len(via) > 5 || r.URL.Scheme != "https" || r.URL.User != nil || r.URL.Port() != "" {
			return http.ErrUseLastResponse
		}
		r.Header = make(http.Header)
		return nil
	}
	return client.Do(req)
}

func bearer(token string) string {
	if token == "" {
		return ""
	}
	return "Bearer " + token
}

func (s *session) response(kind string, res *http.Response, err error) bool {
	if err != nil {
		s.gap(kind, "failed")
		return false
	}
	if res.StatusCode == 200 {
		return true
	}
	res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		s.gap(kind, "denied")
	case 404:
		s.gap(kind, "unavailable")
	case 410:
		s.gap(kind, "expired")
	default:
		s.gap(kind, "failed")
	}
	return false
}

type download struct {
	kind, parent, endpoint, auth, digest, accept string
	zip                                          bool
}

func (s *session) binary(d download) string {
	if s.remaining <= 0 {
		s.gap(d.kind, "limited")
		return ""
	}
	res, err := s.fetch(d.endpoint, d.auth, d.accept)
	if !s.response(d.kind, res, err) {
		return ""
	}
	defer res.Body.Close()
	if res.ContentLength > s.remaining {
		s.gap(d.kind, "limited")
		return ""
	}
	file, err := os.CreateTemp(s.Objects, ".transfer-")
	if err != nil {
		s.gap(d.kind, "failed")
		return ""
	}
	defer os.Remove(file.Name())
	hash := sha256.New()
	writer := io.MultiWriter(file, hash)
	npm := sha512.New()
	if d.kind == "npm_files" {
		writer = io.MultiWriter(writer, npm)
	}
	size, err := io.Copy(writer, io.LimitReader(res.Body, s.remaining+1))
	s.remaining -= size
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if s.remaining < 0 {
		s.gap(d.kind, "limited")
		return ""
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	expected := "sha256:" + sum
	if d.kind == "npm_files" {
		expected = "sha512-" + base64.StdEncoding.EncodeToString(npm.Sum(nil))
	}
	if err != nil || closeErr != nil || d.digest != "" && d.digest != expected {
		s.gap(d.kind, "failed")
		return ""
	}
	if d.zip {
		err = s.checkZIP(file.Name())
	} else {
		err = s.checkBlob(file.Name())
	}
	if err != nil {
		if errors.Is(err, errUnsupported) {
			s.gap(d.kind, "unsupported")
		} else if errors.Is(err, errSensitive) {
			s.gap(d.kind, "redacted")
		} else if errors.Is(err, errLimit) {
			s.gap(d.kind, "limited")
		} else {
			s.gap(d.kind, "failed")
		}
		return ""
	}
	dir := filepath.Join(s.Objects, sum[:2])
	if err := os.MkdirAll(dir, 0700); err != nil {
		s.gap(d.kind, "failed")
		return ""
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		s.gap(d.kind, "failed")
		return ""
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, sum)); err != nil {
		s.gap(d.kind, "failed")
		return ""
	}
	s.report.Objects[sum] = size
	s.save(d.kind, d.parent, record{"sha256": sum, "size": size})
	return sum
}

var errUnsupported = errors.New("unsupported compression")
var errSensitive = errors.New("sensitive content")

func (s *session) checkZIP(path string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	// Inspect streams without extracting filenames. Bound decompression as well.
	budget := min(s.Plan.Extras.Bytes*8, int64(4<<30))
	for _, entry := range z.File {
		if entry.UncompressedSize64 > uint64(budget) {
			return fmt.Errorf("archive too large")
		}
		budget -= int64(entry.UncompressedSize64)
		f, err := entry.Open()
		if err != nil {
			return err
		}
		err = s.scan(f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *session) scan(r io.Reader) error {
	token := []byte(s.client.Token)
	overlap := max(256, len(token))
	buf := make([]byte, overlap+32768)
	offset := 0
	for {
		n, err := r.Read(buf[offset:])
		data := buf[:n+offset]
		if secretText.Match(data) || len(token) > 0 && bytes.Contains(data, token) {
			return errSensitive
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		offset = copy(buf, data[max(0, len(data)-overlap):])
	}
}

// Inspect raw OCI files and gzip layers without unpacking them onto disk.
func (s *session) checkBlob(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	in := bufio.NewReader(f)
	header, _ := in.Peek(4)
	var src io.Reader = in
	if bytes.HasPrefix(header, []byte{0x1f, 0x8b}) {
		reader, err := gzip.NewReader(in)
		if err != nil {
			return err
		}
		defer reader.Close()
		src = reader
	}
	if bytes.Equal(header, []byte{0x28, 0xb5, 0x2f, 0xfd}) {
		return errUnsupported
	}
	reader := &io.LimitedReader{R: src, N: min(s.Plan.Extras.Bytes*8, int64(4<<30)) + 1}
	if err := s.scan(reader); err != nil {
		return err
	}
	if reader.N == 0 {
		return errLimit
	}
	return nil
}
