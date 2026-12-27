// Package export saves the GitHub data associated with a single Git snapshot.
package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/letenkov/forgekeep/internal/github"
	"github.com/letenkov/forgekeep/internal/gitstore"
)

type Options struct {
	Client                 github.Client
	Name                   string
	ID                     int64
	Dir, Objects, Previous string
}
type record map[string]any

func (r record) str(key string) string {
	switch v := r[key].(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}
func (r *record) UnmarshalJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode((*map[string]any)(r))
}

type Summary struct {
	Started  time.Time      `json:"started"`
	Finished time.Time      `json:"finished"`
	Full     time.Time      `json:"last_full"`
	Counts   map[string]int `json:"counts"`
	Errors   []string       `json:"errors"`
}

type exporter struct {
	Options
	ctx     context.Context
	base    string
	summary Summary
	rows    map[string]map[string]record
}

var kinds = []string{"repository", "labels", "milestones", "issues", "pulls", "comments", "reviews", "review_comments",
	"commit_comments", "review_threads", "thread_comments", "discussions", "discussion_comments", "replies", "releases", "assets", "missing"}

func (x *exporter) fail(kind string) {
	if !slices.Contains(x.summary.Errors, kind) {
		x.summary.Errors = append(x.summary.Errors, kind)
	}
}
func (x *exporter) add(kind string, r record) {
	id := r.str("id")
	if id == "" {
		x.fail(kind)
		return
	}
	x.rows[kind][id] = r
}

func (x *exporter) list(kind, path string, visit func(record)) {
	err := github.RepositoryPages(x.ctx, x.Client, x.base+path, x.ID, func(raw json.RawMessage) error {
		var r record
		if json.Unmarshal(raw, &r) != nil || r.str("id") == "" {
			return errors.New("invalid record")
		}
		if visit != nil {
			visit(r)
		} else {
			x.add(kind, r)
		}
		return nil
	})
	if err != nil {
		x.fail(kind)
	}
}

func (x *exporter) since() (string, error) {
	now := x.summary.Started
	x.summary.Full = now
	if x.Previous == "" {
		return "", nil
	}
	var prev Summary
	b, err := os.ReadFile(filepath.Join(x.Previous, "summary.json"))
	if err != nil || json.Unmarshal(b, &prev) != nil || len(prev.Errors) > 0 {
		return "", errors.New("invalid previous export")
	}
	if now.Sub(prev.Full) >= 7*24*time.Hour || prev.Started.After(now) {
		return "", nil
	}
	for _, kind := range []string{"issues", "comments"} {
		if err := readLines(filepath.Join(x.Previous, kind+".jsonl"), func(r record) error { x.add(kind, r); return nil }); err != nil {
			return "", err
		}
	}
	x.summary.Full = prev.Full
	return "since=" + url.QueryEscape(prev.Started.Add(-10*time.Minute).Format(time.RFC3339)), nil
}

func readLines(path string, visit func(record) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	for {
		var r record
		if err := d.Decode(&r); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if err := visit(r); err != nil {
			return err
		}
	}
}

func Capture(ctx context.Context, opt Options) error {
	x := exporter{Options: opt, ctx: ctx, base: "/repos/" + opt.Name, rows: map[string]map[string]record{},
		summary: Summary{Started: time.Now().UTC(), Counts: map[string]int{}, Errors: []string{}}}
	for _, kind := range kinds {
		x.rows[kind] = map[string]record{}
	}
	if err := os.Mkdir(opt.Dir, 0700); err != nil {
		return err
	}
	since, err := x.since()
	if err != nil {
		return err
	}
	var repo record
	if _, err := x.Client.Get(ctx, x.base, &repo); err != nil || repo.str("id") != strconv.FormatInt(opt.ID, 10) {
		x.fail("repository")
		if err := x.write(); err != nil {
			return err
		}
		return errors.New("repository check failed")
	}
	x.add("repository", repo)
	x.resources(since, repo)
	if err := x.write(); err != nil {
		return err
	}
	if len(x.summary.Errors) > 0 {
		return errors.New("partial metadata")
	}
	return ctx.Err()
}
func (x *exporter) resources(since string, repo record) {
	x.list("labels", "/labels", nil)
	x.list("milestones", "/milestones?state=all", nil)
	issues := "/issues?state=all"
	comments := "/issues/comments"
	if since != "" {
		issues += "&" + since
		comments += "?" + since
	}
	// A PR has a different REST ID in the issues feed. Match by number.
	expected := map[string]bool{}
	x.list("issues", issues, func(r record) {
		if _, isPR := r["pull_request"]; isPR {
			expected[r.str("number")] = true
			delete(x.rows["issues"], r.str("id"))
			return
		}
		x.add("issues", r)
	})
	x.list("comments", comments, nil)
	x.list("commit_comments", "/comments", nil)
	x.list("pulls", "/pulls?state=all", func(r record) {
		delete(expected, r.str("number"))
		x.add("pulls", r)
	})
	if len(expected) > 0 {
		x.fail("pulls")
	}
	x.list("review_comments", "/pulls/comments", nil)
	x.pullDetails()
	if repo["has_discussions"] == true {
		x.graph("discussions", repo.str("node_id"))
	}
	x.releases()
}

func (x *exporter) pullDetails() {
	for _, pr := range x.rows["pulls"] {
		if x.ctx.Err() != nil {
			x.fail("pulls")
			return
		}
		n, err := strconv.Atoi(pr.str("number"))
		if err != nil || n < 1 {
			x.fail("pulls")
			continue
		}
		x.list("reviews", fmt.Sprintf("/pulls/%d/reviews", n), func(r record) {
			r["pull_number"] = n
			x.add("reviews", r)
		})
		x.graph("review_threads", pr.str("node_id"))
	}
}
func (x *exporter) releases() {
	x.list("releases", "/releases", nil)
	for _, release := range x.rows["releases"] {
		n, err := strconv.ParseInt(release.str("id"), 10, 64)
		if err != nil || n <= 0 {
			x.fail("releases")
			continue
		}
		expected := map[string]record{}
		embedded, _ := release["assets"].([]any)
		delete(release, "assets")
		for _, asset := range embedded {
			fields, _ := asset.(map[string]any)
			row := record(fields)
			expected[row.str("id")] = row
		}
		x.list("assets", fmt.Sprintf("/releases/%d/assets", n), func(r record) {
			delete(expected, r.str("id"))
			r["release_id"] = n
			if err := x.download(r); err != nil {
				x.fail("assets")
				x.add("missing", record{"id": r.str("id"), "release_id": n, "name": r.str("name"), "reason": "asset unavailable or invalid"})
			}
			x.add("assets", r)
		})
		for id, asset := range expected {
			x.fail("assets")
			x.add("missing", record{"id": id, "name": asset.str("name"), "release_id": n, "reason": "asset missing from list"})
		}
	}
}

var links = regexp.MustCompile("(?i)https?://[^\\s<>\\x22)]+")

func clean(v any, token string) any {
	switch a := v.(type) {
	case string:
		if token != "" && strings.Contains(a, token) {
			a = strings.ReplaceAll(a, token, "[redacted]")
		}
		return links.ReplaceAllStringFunc(a, func(raw string) string {
			u, err := url.Parse(raw)
			if err != nil {
				return "[redacted URL]"
			}
			hasUser := u.User != nil
			u.User = nil
			params, err := url.ParseQuery(u.RawQuery)
			if err != nil {
				u.RawQuery = ""
				u.Fragment = ""
			}
			for k := range params {
				key := strings.ToLower(k)
				if strings.Contains(key, "signature") || strings.Contains(key, "token") || strings.HasPrefix(key, "x-amz-") ||
					key == "jwt" || key == "sig" || key == "expires" || key == "policy" || strings.HasPrefix(key, "x-goog-") {
					u.RawQuery = ""
					u.Fragment = ""
					break
				}
			}
			if (u.RawQuery == "" && strings.Contains(raw, "?")) || hasUser {
				return u.String()
			}
			return raw
		})
	case map[string]any:
		for k, val := range a {
			a[k] = clean(val, token)
		}
	case []any:
		for i, val := range a {
			a[i] = clean(val, token)
		}
	}
	return v
}

// Embedded uploads are reported without fetching user-controlled links.
func (x *exporter) attachments() {
	for kind, rows := range x.rows {
		if kind == "missing" {
			continue
		}
		for id, r := range rows {
			for i, link := range links.FindAllString(r.str("body"), -1) {
				u, err := url.Parse(link)
				if err != nil {
					continue
				}
				host := strings.ToLower(u.Hostname())
				if host == "user-images.githubusercontent.com" || host == "private-user-images.githubusercontent.com" ||
					(host == "github.com" && (strings.HasPrefix(u.Path, "/user-attachments/") || strings.Contains(u.Path, "/files/") || strings.Contains(u.Path, "/assets/"))) {
					x.add("missing", record{"id": fmt.Sprintf("%s-%s-%d", kind, id, i), "source_id": id, "kind": kind,
						"url": link, "reason": "embedded attachment not downloaded"})
				}
			}
		}
	}
}

func (x *exporter) write() error {
	x.attachments()
	for _, kind := range kinds {
		rows := x.rows[kind]
		x.summary.Counts[kind] = len(rows)
		err := gitstore.Atomic(filepath.Join(x.Dir, kind+".jsonl"), func(w io.Writer) error {
			enc := json.NewEncoder(w)
			for _, key := range slices.Sorted(maps.Keys(rows)) {
				if err := enc.Encode(clean(map[string]any(rows[key]), x.Client.Token)); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	x.summary.Finished = time.Now().UTC()
	return gitstore.WriteJSON(filepath.Join(x.Dir, "summary.json"), x.summary)
}
