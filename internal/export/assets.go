package export

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/letenkov/forgekeep/internal/gitstore"
)

var invalidAsset = errors.New("invalid asset")

func (x *exporter) download(r record) error {
	id, err := strconv.ParseInt(r.str("id"), 10, 64)
	if err != nil || id <= 0 {
		return invalidAsset
	}
	size, err := strconv.ParseInt(r.str("size"), 10, 64)
	if err != nil || size < 0 || size > 1<<50 {
		return invalidAsset
	}
	endpoint := fmt.Sprintf("https://api.github.com%s/releases/assets/%d", x.base, id)
	req, err := http.NewRequestWithContext(x.ctx, "GET", endpoint, nil)
	if err != nil {
		return invalidAsset
	}
	req.Header.Set("Accept", "application/octet-stream")
	if x.Client.Token != "" {
		req.Header.Set("Authorization", "Bearer "+x.Client.Token)
	}
	client := *x.Client.HTTP
	client.Timeout = 2 * time.Hour
	client.Jar = nil
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		host := strings.ToLower(req.URL.Hostname())
		if len(via) > 5 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Port() != "" ||
			!(strings.HasSuffix(host, ".githubusercontent.com") || host == "github.com" || host == "api.github.com") {
			return http.ErrUseLastResponse
		}
		req.Header = make(http.Header)
		req.Header.Set("Accept", "application/octet-stream")
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return invalidAsset
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return invalidAsset
	}
	f, err := os.CreateTemp(x.Objects, ".asset-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, size+1))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || n != size {
		return invalidAsset
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if digest := r.str("digest"); digest != "" && digest != "sha256:"+hash {
		return invalidAsset
	}
	dir := filepath.Join(x.Objects, hash[:2])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return invalidAsset
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, hash)); err != nil {
		return err
	}
	r["sha256"] = hash
	return nil
}

func Verify(dir, objects string) (map[string]string, error) {
	files := map[string]string{}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return nil, errors.New("missing metadata")
	}
	for _, kind := range append([]string{"summary"}, kinds...) {
		name := kind + ".jsonl"
		if kind == "summary" {
			name = "summary.json"
		}
		hash, _, err := gitstore.Digest(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files["metadata/"+name] = hash
	}
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	var summary Summary
	if err != nil || json.Unmarshal(b, &summary) != nil || len(summary.Errors) != 0 || summary.Finished.IsZero() {
		return nil, errors.New("incomplete metadata")
	}
	index := map[string]int64{}
	err = readLines(filepath.Join(dir, "assets.jsonl"), func(r record) error {
		size, err := strconv.ParseInt(r.str("size"), 10, 64)
		if err != nil || size < 0 {
			return invalidAsset
		}
		index[r.str("sha256")] = size
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, gitstore.ValidateLFS(objects, index)
}
