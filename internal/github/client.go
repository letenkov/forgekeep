package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const host = "https://api.github.com"

type Client struct {
	HTTP  *http.Client
	Token string
}

func retryDelay(h http.Header, attempt int) time.Duration {
	delay := time.Second << attempt
	if raw := h.Get("Retry-After"); raw != "" {
		if n, err := strconv.ParseUint(raw, 10, 32); err == nil {
			return time.Duration(n) * time.Second
		}
		if t, err := http.ParseTime(raw); err == nil {
			return time.Until(t)
		}
	}
	if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && h.Get("X-RateLimit-Remaining") == "0" {
		return max(delay, time.Until(time.Unix(n, 0)))
	}
	return delay
}

func (c Client) Get(ctx context.Context, path string, out any) (string, error) {
	return c.request(ctx, path, nil, out)
}

func (c Client) GraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	_, err = c.request(ctx, "/graphql", body, out)
	return err
}

func (c Client) request(ctx context.Context, path string, body []byte, out any) (string, error) {
	client := *c.HTTP
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		method := "GET"
		if body != nil {
			method = "POST"
		}
		req, err := http.NewRequestWithContext(ctx, method, host+path, bytes.NewReader(body))
		if err != nil {
			return "", fmt.Errorf("invalid request")
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		res, err := client.Do(req)
		delay := time.Second << attempt
		reason := "temporary network failure"
		if err == nil {
			data, readErr := io.ReadAll(io.LimitReader(res.Body, 64<<20))
			res.Body.Close()
			code := res.StatusCode
			if code == 200 && readErr == nil {
				if json.Unmarshal(data, out) != nil {
					return "", fmt.Errorf("invalid JSON")
				}
				return strings.Join(res.Header.Values("Link"), ","), nil
			}
			limited := code == 429 || code == 403 && (res.Header.Get("Retry-After") != "" ||
				res.Header.Get("X-RateLimit-Remaining") == "0" || strings.Contains(strings.ToLower(string(data)), "rate limit"))
			switch {
			case limited:
				reason = fmt.Sprintf("rate limited HTTP %d", code)
				delay = retryDelay(res.Header, attempt)
				if res.Header.Get("Retry-After") == "" && res.Header.Get("X-RateLimit-Remaining") != "0" {
					delay = max(delay, time.Minute<<attempt)
				}
			case code >= 500 || code == 408:
				reason = fmt.Sprintf("temporary HTTP %d", code)
				delay = retryDelay(res.Header, attempt)
			case code == 401 || code == 403:
				return "", fmt.Errorf("access denied HTTP %d", code)
			case code == 404:
				return "", fmt.Errorf("missing or inaccessible HTTP 404")
			case code != 200:
				return "", fmt.Errorf("HTTP %d", code)
			}
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if attempt >= 2 || delay > 2*time.Minute {
			return "", fmt.Errorf("%s", reason)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delay):
		}
	}
}

var nextLink = regexp.MustCompile(`(?i)<([^>]+)>\s*;\s*rel\s*=\s*(?:"next"|next)(?:\s*[,;]|$)`)
var nextRel = regexp.MustCompile(`(?i);\s*rel\s*=\s*"?next\b`)

func Pages[T any](ctx context.Context, c Client, path string, visit func(T) error) error {
	return pages(ctx, c, path, "", visit)
}

// OrganizationRepos binds numeric pagination links to the ID from the membership list.
func OrganizationRepos[T any](ctx context.Context, c Client, login string, id int64, visit func(T) error) error {
	path := "/orgs/" + login + "/repos?type=all&sort=full_name"
	alias := ""
	if id > 0 {
		alias = fmt.Sprintf("/organizations/%d/repos", id)
	}
	return pages(ctx, c, path, alias, visit)
}

// RepositoryPages accepts the canonical numeric path only for the checked repository.
func RepositoryPages[T any](ctx context.Context, c Client, path string, id int64, visit func(T) error) error {
	parts := strings.SplitN(strings.SplitN(path, "?", 2)[0], "/", 5)
	if len(parts) != 5 || parts[1] != "repos" || id <= 0 {
		return fmt.Errorf("invalid repository path")
	}
	return pages(ctx, c, path, fmt.Sprintf("/repositories/%d/%s", id, parts[4]), visit)
}

func pages[T any](ctx context.Context, c Client, path, alias string, visit func(T) error) error {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	base := path + sep + "per_page=100&page="
	target := base + "1"
	seen := map[string]bool{}
	for page := 1; page <= 10000; page++ {
		if seen[target] {
			return fmt.Errorf("pagination cycle")
		}
		seen[target] = true
		batch := []T{}
		link, err := c.Get(ctx, target, &batch)
		if err != nil {
			return fmt.Errorf("%s page %d: %w", path, page, err)
		}
		if batch == nil {
			return fmt.Errorf("%s returned null", path)
		}
		for _, item := range batch {
			if err := visit(item); err != nil {
				return err
			}
		}
		next := nextLink.FindAllStringSubmatch(link, -1)
		if len(next) == 0 {
			if nextRel.MatchString(link) {
				return fmt.Errorf("invalid next link")
			}
			if link != "" || len(batch) < 100 {
				return nil
			}
			target = base + strconv.Itoa(page+1)
			continue
		}
		u, err := url.Parse(next[0][1])
		if len(next) != 1 || err != nil || u.Scheme != "https" || u.Host != "api.github.com" || u.User != nil ||
			u.Fragment != "" || (u.EscapedPath() != strings.SplitN(path, "?", 2)[0] &&
			(alias == "" || alias != u.EscapedPath())) {
			return fmt.Errorf("untrusted pagination link")
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return fmt.Errorf("invalid pagination query")
		}
		if values, ok := query["page"]; ok && (len(values) != 1 || values[0] != strconv.Itoa(page+1)) {
			return fmt.Errorf("skipped or repeated page")
		}
		original, _ := url.Parse(base + "1")
		for key, values := range original.Query() {
			if key == "page" {
				continue
			}
			if actual, ok := query[key]; ok && !slices.Equal(values, actual) {
				return fmt.Errorf("pagination parameters changed")
			}
			query[key] = values
		}
		u.RawQuery = query.Encode()
		target = u.RequestURI()
	}
	return fmt.Errorf("pagination limit")
}
