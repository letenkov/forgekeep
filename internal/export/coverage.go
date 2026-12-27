package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/github"
	"github.com/letenkov/forgekeep/internal/plan"
)

type Access func(context.Context, *http.Client, plan.Account) (github.Client, error)

type Coverage struct {
	Profile string         `json:"profile"`
	Scope   string         `json:"scope"`
	Kind    string         `json:"kind"`
	Count   int            `json:"count"`
	Status  string         `json:"status"`
	Gaps    map[string]int `json:"gaps,omitempty"`
}
type Report struct {
	Started  time.Time            `json:"started"`
	Finished time.Time            `json:"finished"`
	Rows     map[string]*Coverage `json:"coverage"`
	Objects  map[string]int64     `json:"objects"`
	Failed   bool                 `json:"failed"`
	Warnings int                  `json:"warnings"`
}

type Collector struct {
	Plan    plan.Plan
	HTTP    *http.Client
	Access  Access
	Objects string
}
type session struct {
	Collector
	ctx            context.Context
	client         github.Client
	report         Report
	out            *json.Encoder
	profile, scope string
	remaining      int64
	repoID         int64
	writeErr       error
}

func Validate(p plan.Plan) error {
	e := p.Extras
	if e == nil {
		return nil
	}
	if !e.Enabled() || e.Bytes <= 0 || e.Bytes > 1<<40 {
		return errors.New("invalid extra download limit")
	}
	for _, n := range []int{e.Runs, e.Logs, e.Artifacts, e.Pages, e.Packages, e.Images} {
		if n < 0 || n > 10000 {
			return errors.New("extra limits must be 0..10000")
		}
	}
	if e.Accounts || e.Artifacts+e.Runs+e.Pages+e.Logs > 0 {
		known := make(map[string]bool)
		for _, a := range p.Profiles {
			known[a.Login] = true
		}
		for _, entry := range p.Repos {
			if entry == nil || len(entry.Sources["api"]) == 0 {
				return errors.New("missing API sources for extra export")
			}
			for _, login := range entry.Sources["api"] {
				if !known[login] {
					return errors.New("unknown API source for extra export")
				}
			}
		}
	}
	if e.Orgs != "" {
		for _, org := range strings.Split(e.Orgs, ",") {
			if !discovery.LoginPattern.MatchString(org) {
				return errors.New("invalid organization")
			}
			found := false
			for _, a := range p.Profiles {
				o := a.Organizations[strings.ToLower(org)]
				if o != nil && o.Explicit {
					found = true
				}
			}
			if !found {
				return errors.New("organization must be explicit in plan")
			}
		}
	}
	return nil
}

func (s *session) row(kind string) *Coverage {
	key := s.profile + ":" + s.scope + ":" + kind
	if s.report.Rows[key] == nil {
		s.report.Rows[key] = &Coverage{
			Profile: s.profile, Scope: s.scope, Kind: kind, Status: "empty", Gaps: map[string]int{},
		}
	}
	return s.report.Rows[key]
}

func (s *session) gap(kind, reason string) {
	r := s.row(kind)
	r.Gaps[reason]++
	if r.Count > 0 {
		r.Status = "partial"
	} else if r.Status == "empty" || reason == "failed" || r.Status == "limited" {
		r.Status = reason
	}
	if reason == "failed" || (kind == "profile" && (reason == "denied" || reason == "unavailable")) {
		s.report.Failed = true
	}
	if reason != "excluded" {
		s.report.Warnings++
	}
}

func (s *session) problem(kind string, err error) {
	switch {
	case strings.Contains(err.Error(), "rate limited"):
		s.gap(kind, "failed")
	case errors.Is(err, errLimit):
		s.gap(kind, "limited")
	case strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "HTTP 401"):
		s.gap(kind, "denied")
	case strings.Contains(err.Error(), "HTTP 404"):
		s.gap(kind, "unavailable")
	default:
		s.gap(kind, "failed")
	}
}

var secretText = regexp.MustCompile(
	`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|\b(gh[pousr]_|github_pat_)[a-z0-9_]{12,}` +
		`|\b(password|secret|access_token|api_key)\s*[:=]\s*[^\s]{4,}`,
)

func redact(v any, token string, changed *bool) any {
	switch a := v.(type) {
	case map[string]any:
		for k, val := range a {
			key := strings.ToLower(k)
			if strings.Contains(key, "token") || strings.Contains(key, "secret") ||
				strings.Contains(key, "private_key") || key == "password" || key == "authorization" {
				delete(a, k)
				*changed = true
			} else {
				a[k] = redact(val, token, changed)
			}
		}
	case []any:
		for i, val := range a {
			a[i] = redact(val, token, changed)
		}
	case string:
		if secretText.MatchString(a) || token != "" && strings.Contains(a, token) {
			*changed = true
			return "[redacted]"
		}
	}
	return v
}

func (s *session) save(kind, parent string, data record) {
	if s.writeErr != nil {
		return
	}
	row := s.row(kind)
	changed := false
	payload := redact(clean(map[string]any(data), ""), s.client.Token, &changed)
	if changed {
		s.gap(kind, "redacted")
	}
	s.writeErr = s.out.Encode(record{
		"profile": s.profile, "scope": s.scope, "kind": kind, "parent": parent, "data": payload,
	})
	row.Count++
	row.Status = "saved"
	if len(row.Gaps) > 0 {
		row.Status = "partial"
	}
}

var errLimit = errors.New("limit")

func (s *session) list(kind, path, parent string, limit int) []record {
	s.row(kind)
	rows := []record{}
	visit := func(r record) error {
		if limit > 0 && len(rows) >= limit {
			return errLimit
		}
		if r == nil {
			return errors.New("missing entry")
		}
		s.save(kind, parent, r)
		rows = append(rows, r)
		return s.writeErr
	}
	var err error
	if strings.HasPrefix(path, "/repos/") {
		err = github.RepositoryPages(s.ctx, s.client, path, s.repoID, visit)
	} else {
		err = github.Pages(s.ctx, s.client, path, visit)
	}
	if err != nil {
		s.problem(kind, err)
	}
	return rows
}

func (s *session) one(kind, path, parent string) record {
	var r record
	if _, err := s.client.Get(s.ctx, path, &r); err != nil {
		s.problem(kind, err)
		return nil
	}
	if r == nil {
		s.gap(kind, "failed")
		return nil
	}
	s.save(kind, parent, r)
	return r
}

func (c Collector) Capture(ctx context.Context, w io.Writer) (Report, error) {
	if c.Plan.Extras == nil || c.HTTP == nil || c.Access == nil {
		return Report{}, errors.New("missing export settings")
	}
	if err := Validate(c.Plan); err != nil {
		return Report{}, err
	}
	s := session{Collector: c, ctx: ctx, out: json.NewEncoder(w), remaining: c.Plan.Extras.Bytes,
		report: Report{Started: time.Now().UTC(), Rows: map[string]*Coverage{}, Objects: map[string]int64{}}}
	for _, a := range c.Plan.Profiles {
		s.profile = a.Login
		s.scope = "user/" + a.Login
		client, err := c.Access(ctx, c.HTTP, a)
		if err != nil {
			s.gap("identity", "failed")
			continue
		}
		s.client = client
		s.owner(a)
		for _, repo := range c.Plan.Repos {
			e := c.Plan.Extras
			if !e.Accounts && e.Artifacts+e.Runs+e.Pages+e.Logs == 0 {
				break
			}
			if !slices.Contains(repo.Sources["api"], a.Login) {
				continue
			}
			s.scope = "repo/" + repo.Name
			owner := repo.OwnerName()
			if !strings.EqualFold(owner, a.Login) {
				o := a.Organizations[owner]
				if o == nil || !o.Explicit || !slices.Contains(strings.Split(strings.ToLower(e.Orgs), ","), owner) {
					s.gap("repository", "excluded")
					continue
				}
			}
			s.repository(repo)
			if ctx.Err() != nil {
				return s.report, ctx.Err()
			}
		}
		if s.writeErr != nil {
			return s.report, s.writeErr
		}
	}
	s.report.Finished = time.Now().UTC()
	return s.report, ctx.Err()
}

func (s *session) owner(a plan.Account) {
	e := s.Plan.Extras
	base := "/users/" + a.Login
	if e.Accounts {
		user := s.one("profile", base, "")
		gists := base + "/gists"
		userPath := base
		if a.Mode == "auth" {
			gists = "/gists"
			userPath = "/user"
		}
		s.list("stars", userPath+"/starred", "", 0)
		s.list("subscriptions", userPath+"/subscriptions", "", 0)
		s.gists(gists)
		s.projects("User", user.str("node_id"))
	}
	if e.Packages > 0 || e.Images > 0 {
		s.packages(base, a.Login)
	}
	allowed := strings.Split(strings.ToLower(e.Orgs), ",")
	for _, name := range slices.Sorted(maps.Keys(a.Organizations)) {
		o := a.Organizations[name]
		s.scope = "org/" + name
		if o == nil || !o.Explicit || !slices.Contains(allowed, name) {
			s.gap("organization", "excluded")
			continue
		}
		path := "/orgs/" + name
		org := s.one("profile", path, "")
		s.list("members", path+"/members", "", 0)
		for _, team := range s.list("teams", path+"/teams", "", 0) {
			slug := team.str("slug")
			if !safePart(slug) {
				s.gap("team_members", "failed")
				continue
			}
			s.list("team_members", path+"/teams/"+url.PathEscape(slug)+"/members", team.str("id"), 0)
		}
		s.rules(path)
		s.projects("Organization", org.str("node_id"))
		if e.Packages > 0 || e.Images > 0 {
			s.packages(path, name)
		}
	}
}

func safePart(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}

var hexID = regexp.MustCompile("^[0-9a-fA-F]{1,64}$")

func (s *session) gists(path string) {
	s.row("gist_revisions")
	for _, g := range s.list("gists", path, "", 0) {
		id := g.str("id")
		if !hexID.MatchString(id) {
			s.gap("gist_revisions", "failed")
			continue
		}
		base := "/gists/" + id
		for _, commit := range s.list("gist_commits", base+"/commits", id, 0) {
			sha := commit.str("version")
			if !hexID.MatchString(sha) {
				s.gap("gist_revisions", "failed")
				continue
			}
			r := s.one("gist_revisions", base+"/"+sha, id)
			if r == nil {
				continue
			}
			files, _ := r["files"].(map[string]any)
			for _, entry := range files {
				file, _ := entry.(map[string]any)
				if file["truncated"] == true || file["content"] == nil {
					s.gap("gist_revisions", "truncated")
				}
			}
		}
	}
}

func (s *session) rules(base string) {
	for _, r := range s.list("rulesets", base+"/rulesets", "", 0) {
		id, err := strconv.ParseInt(r.str("id"), 10, 64)
		if err != nil || id <= 0 {
			s.gap("ruleset_details", "failed")
			continue
		}
		s.one("ruleset_details", fmt.Sprintf("%s/rulesets/%d", base, id), r.str("id"))
	}
}

func (s *session) repository(e *plan.Entry) {
	s.repoID = e.ID
	base := "/repos/" + e.Name
	var repo record
	if _, err := s.client.Get(s.ctx, base, &repo); err != nil {
		s.problem("repository", err)
		return
	}
	if repo.str("id") != strconv.FormatInt(e.ID, 10) {
		s.gap("repository", "failed")
		return
	}
	if s.Plan.Extras.Accounts {
		s.list("collaborators", base+"/collaborators", "", 0)
		s.list("repository_teams", base+"/teams", "", 0)
		s.rules(base)
		s.row("protections")
		for _, branch := range s.list("protected_branches", base+"/branches?protected=true", "", 0) {
			name := branch.str("name")
			if name == "" || name == ".." || name == "." {
				s.gap("protections", "failed")
				continue
			}
			s.one("protections", base+"/branches/"+url.PathEscape(name)+"/protection", name)
		}
		if repo["has_pages"] == true {
			s.one("pages_source", base+"/pages", "")
		} else {
			s.row("pages_source")
		}
	}
	s.actions(base)
}
