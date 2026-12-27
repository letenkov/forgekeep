package vault

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/export"
	"github.com/letenkov/forgekeep/internal/github"
	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]+$`)

func validate(p plan.Plan) error {
	invalid := errors.New("invalid or partial plan")
	if p.Version != 1 || p.Partial || len(p.Repos) == 0 || len(p.Repos) != p.Unique {
		return invalid
	}
	profiles := map[string]bool{}
	for _, a := range p.Profiles {
		if !discovery.LoginPattern.MatchString(a.Login) || profiles[a.Login] || (a.Mode != "auth" && a.Mode != "public") || len(a.Errors) > 0 {
			return invalid
		}
		profiles[a.Login] = true
	}
	ids := map[int64]bool{}
	for _, e := range p.Repos {
		if e == nil || e.ID <= 0 || ids[e.ID] || !repoName.MatchString(e.Name) ||
			strings.HasSuffix(e.Name, "/.") || strings.HasSuffix(e.Name, "/..") || len(e.Sources["git"]) == 0 {
			return invalid
		}
		if p.Metadata && !slices.Contains(e.Sources["api"], e.Sources["git"][0]) {
			return errors.New("Git profile missing from API sources")
		}
		ids[e.ID] = true
		for _, login := range e.Sources["git"] {
			if !profiles[login] {
				return invalid
			}
		}
	}
	return export.Validate(p)
}

type Resolver func(context.Context, *plan.Entry, plan.Account) (gitstore.Source, error)

func GitHub(h *http.Client) Resolver {
	return func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
		var s gitstore.Source
		c, err := accountClient(ctx, h, a)
		if err != nil {
			return s, err
		}
		var repo struct {
			ID   int64
			Name string `json:"full_name"`
			Wiki *bool  `json:"has_wiki"`
		}
		if _, err := c.Get(ctx, "/repos/"+e.Name, &repo); err != nil {
			return s, err
		}
		if repo.ID != e.ID || !strings.EqualFold(repo.Name, e.Name) || repo.Wiki == nil {
			return s, errors.New("repository identity or wiki status changed")
		}
		return gitstore.Source{URL: "https://github.com/" + e.Name + ".git", Token: c.Token, Wiki: *repo.Wiki}, nil
	}
}

func accountClient(ctx context.Context, h *http.Client, a plan.Account) (github.Client, error) {
	c := github.Client{HTTP: h}
	if a.Mode == "auth" {
		p := discovery.Profile{Login: a.Login, Mode: a.Mode, Env: a.Env, GH: a.GH}
		if p.Env == "" && !p.GH {
			p.Env = "FORGEKEEP_TOKEN_" + strings.ToUpper(strings.ReplaceAll(a.Login, "-", "_"))
		}
		c.Token = p.Token(ctx)
		var me struct{ Login string }
		if c.Token == "" || strings.ContainsAny(c.Token, "\r\n\x00") {
			return c, errors.New("missing or invalid credential")
		}
		if _, err := c.Get(ctx, "/user", &me); err != nil || !strings.EqualFold(a.Login, me.Login) {
			return c, errors.New("identity check failed")
		}
	}

	return c, nil
}
