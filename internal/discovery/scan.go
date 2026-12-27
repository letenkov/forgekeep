package discovery

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/letenkov/forgekeep/internal/github"
)

type Repo struct {
	ID         int64  `json:"id"`
	Name       string `json:"full_name"`
	Private    bool   `json:"private"`
	Fork       bool   `json:"fork"`
	Archived   bool   `json:"archived"`
	Size       *int64 `json:"size"`
	Visibility string `json:"visibility"`
	Owner      struct {
		Type string `json:"type"`
	} `json:"owner"`
	Updated string `json:"updated_at"`
}

func (r Repo) OwnerName() string { return strings.ToLower(strings.SplitN(r.Name, "/", 2)[0]) }

type Org struct {
	Login      string `json:"login"`
	Membership bool   `json:"membership"`
	Owner      bool   `json:"repository_owner"`
	Explicit   bool   `json:"explicit"`
	Error      string `json:"error,omitempty"`
}
type Result struct {
	Repos       []Repo
	Orgs        map[string]*Org
	Memberships []string
	Errors      []string
}

func (s *Result) org(login string) *Org {
	key := strings.ToLower(login)
	if s.Orgs[key] == nil {
		s.Orgs[key] = &Org{Login: key}
	}
	return s.Orgs[key]
}
func (s *Result) record(err error) {
	if err != nil {
		s.Errors = append(s.Errors, err.Error())
	}
}

type identity struct {
	Login string
	ID    int64
}

func Scan(ctx context.Context, h *http.Client, p Profile) Result {
	s := Result{Repos: []Repo{}, Orgs: map[string]*Org{}, Memberships: []string{}, Errors: []string{}}
	for _, org := range p.Expected {
		o := s.org(org)
		o.Explicit = true
		o.Error = "not queried"
	}
	c := github.Client{HTTP: h, Token: p.Token(ctx)}
	base := "/users/" + p.Login
	repos := base + "/repos?type=owner&sort=full_name"
	if p.Mode == "auth" {
		if c.Token == "" {
			s.record(fmt.Errorf("missing token"))
			return s
		}
		var me identity
		if _, err := c.Get(ctx, "/user", &me); err != nil {
			s.record(err)
			return s
		}
		if !strings.EqualFold(me.Login, p.Login) {
			s.record(fmt.Errorf("token identity mismatch"))
			return s
		}
		base = "/user"
		affiliation := "owner,organization_member"
		if p.Outside {
			affiliation += ",collaborator"
		}
		repos = "/user/repos?affiliation=" + affiliation + "&sort=full_name"
	}
	add := func(r Repo) error {
		_, name, _ := strings.Cut(r.Name, "/")
		if r.ID <= 0 || !LoginPattern.MatchString(r.OwnerName()) || name == "" || strings.Contains(name, "/") {
			return fmt.Errorf("invalid repository")
		}
		if r.Owner.Type == "Organization" {
			s.org(r.OwnerName()).Owner = true
		}
		s.Repos = append(s.Repos, r)
		return nil
	}
	s.record(github.Pages(ctx, c, repos, add))
	membershipIDs := make(map[string]int64)
	s.record(github.Pages(ctx, c, base+"/orgs", func(org identity) error {
		if !LoginPattern.MatchString(org.Login) {
			return fmt.Errorf("invalid organization")
		}
		o := s.org(org.Login)
		if !o.Membership {
			membershipIDs[o.Login] = org.ID
			s.Memberships = append(s.Memberships, org.Login)
		}
		o.Membership = true
		o.Error = "not queried"
		return nil
	}))
	targets := slices.Clone(s.Memberships)
	for _, login := range p.Expected {
		if !slices.ContainsFunc(targets, func(v string) bool { return strings.EqualFold(v, login) }) {
			targets = append(targets, login)
		}
	}
	for _, login := range targets {
		if ctx.Err() != nil {
			s.record(ctx.Err())
			break
		}
		o := s.org(login)
		err := github.OrganizationRepos(ctx, c, login, membershipIDs[o.Login], add)
		o.Error = ""
		if err != nil {
			o.Error = err.Error()
			s.record(err)
		}
	}
	return s
}
