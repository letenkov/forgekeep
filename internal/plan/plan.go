package plan

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/letenkov/forgekeep/internal/discovery"
)

type Counts struct {
	Unique   int   `json:"unique"`
	Forks    int   `json:"forks"`
	Archived int   `json:"archived"`
	Private  int   `json:"private"`
	Internal int   `json:"internal"`
	GitKiB   int64 `json:"git_estimate_kib"`
	Unknown  int   `json:"unknown_git_sizes"`
}

func (c *Counts) add(r discovery.Repo) {
	c.Unique++
	if r.Fork {
		c.Forks++
	}
	if r.Archived {
		c.Archived++
	}
	if r.Visibility == "internal" {
		c.Internal++
	} else if r.Private || r.Visibility == "private" {
		c.Private++
	}
	if r.Size == nil || *r.Size < 0 {
		c.Unknown++
	} else {
		c.GitKiB += *r.Size
	}
}

type Summary struct {
	Counts
	Skips map[string]string `json:"skips"`
}
type Organization struct {
	discovery.Org
	Summary
}
type Account struct {
	Env   string `json:"token_env,omitempty"`
	GH    bool   `json:"gh,omitempty"`
	Login string `json:"login"`
	Mode  string `json:"mode"`
	Summary
	Organizations map[string]*Organization `json:"organizations"`
	Errors        []string                 `json:"errors"`
}
type Entry struct {
	discovery.Repo
	Sources map[string][]string `json:"sources"`
}
type Extras struct {
	Accounts  bool   `json:"accounts"`
	Orgs      string `json:"orgs"`
	Runs      int    `json:"runs"`
	Logs      int    `json:"logs"`
	Artifacts int    `json:"artifacts"`
	Packages  int    `json:"packages"`
	Images    int    `json:"images"`
	Pages     int    `json:"pages"`
	Bytes     int64  `json:"bytes"`
}

func (e Extras) Enabled() bool {
	e.Bytes = 0
	return e != (Extras{})
}

type Plan struct {
	Extras   *Extras `json:"extras,omitempty"`
	Metadata bool    `json:"metadata,omitempty"`
	Previous string  `json:"previous_run,omitempty"`
	Version  int     `json:"plan_version"`
	Partial  bool    `json:"partial"`
	Counts
	Free        *uint64   `json:"free_bytes"`
	LFS         *uint64   `json:"lfs_bytes"`
	Attachments *uint64   `json:"attachment_bytes"`
	Profiles    []Account `json:"profiles"`
	Repos       []*Entry  `json:"repositories"`
}

// Prefer the most recently updated observation and use a stable tie breaker.
func prefer(a, b discovery.Repo) bool {
	if a.Updated != b.Updated {
		return a.Updated > b.Updated
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	if a.Private != b.Private {
		return a.Private
	}
	if a.Visibility != b.Visibility {
		return a.Visibility > b.Visibility
	}
	if a.Archived != b.Archived {
		return a.Archived
	}
	if a.Fork != b.Fork {
		return a.Fork
	}
	if a.Owner.Type != b.Owner.Type {
		return a.Owner.Type > b.Owner.Type
	}
	return a.Size != nil && (b.Size == nil || *a.Size > *b.Size)
}

func Build(ctx context.Context, h *http.Client, cfg discovery.Config) Plan {
	plan := Plan{Version: 1, Profiles: []Account{}, Repos: []*Entry{}}
	index := map[int64]*Entry{}
	names := map[int64]string{}
	conflicts := map[int64]bool{}
	for _, p := range cfg.Profiles {
		result := discovery.Scan(ctx, h, p)
		a := Account{Login: p.Login, Mode: p.Mode, Env: p.Env, GH: p.GH, Errors: result.Errors, Organizations: map[string]*Organization{}}
		a.Skips = map[string]string{}
		for key, o := range result.Orgs {
			org := &Organization{Org: *o}
			org.Skips = map[string]string{}
			a.Organizations[key] = org
		}
		local := map[int64]discovery.Repo{}
		excluded := map[int64]bool{}
		for _, r := range result.Repos {
			if name, ok := names[r.ID]; ok && name != r.Name {
				conflicts[r.ID] = true
			}
			names[r.ID] = r.Name
			if p.Filter(r.Name) == "excluded" {
				excluded[r.ID] = true
			}
			if old, ok := local[r.ID]; !ok || prefer(r, old) {
				local[r.ID] = r
			}
		}
		for _, id := range slices.Sorted(maps.Keys(local)) {
			r := local[id]
			org := a.Organizations[r.OwnerName()]
			reason := p.Filter(r.Name)
			if excluded[id] {
				reason = "excluded"
			}
			if reason != "" {
				a.Skips[r.Name] = reason
				if org != nil {
					org.Skips[r.Name] = reason
				}
				continue
			}
			a.add(r)
			if org != nil {
				org.add(r)
			}
			e := index[id]
			if e == nil {
				e = &Entry{Repo: r, Sources: map[string][]string{"git": {}, "api": {}}}
				index[id] = e
			} else if prefer(r, e.Repo) {
				e.Repo = r
			}
			for component := range e.Sources {
				e.Sources[component] = append(e.Sources[component], p.Login)
			}
		}
		for _, pattern := range p.Include {
			if !slices.ContainsFunc(result.Repos, func(r discovery.Repo) bool { return discovery.Matches(pattern, r.Name) }) {
				a.Skips[pattern] = "not observed"
				owner, _, _ := strings.Cut(pattern, "/")
				if org := a.Organizations[strings.ToLower(owner)]; org != nil {
					org.Skips[pattern] = "not observed"
				}
				a.Errors = append(a.Errors, "include not observed: "+pattern)
			}
		}
		plan.Profiles = append(plan.Profiles, a)
		if ctx.Err() != nil {
			plan.Partial = true
			break
		}
	}
	owners := map[string]int64{}
	ambiguous := map[int64]bool{}
	for _, id := range slices.Sorted(maps.Keys(index)) {
		e := index[id]
		key := strings.ToLower(e.Name)
		if prior, ok := owners[key]; ok {
			ambiguous[id], ambiguous[prior] = true, true
		}
		owners[key] = id
		plan.add(e.Repo)
		plan.Repos = append(plan.Repos, e)
	}
	ambiguousIDs := slices.Sorted(maps.Keys(ambiguous))
	conflictIDs := slices.Sorted(maps.Keys(conflicts))
	for i := range plan.Profiles {
		a := &plan.Profiles[i]
		for _, id := range conflictIDs {
			if e := index[id]; e != nil && slices.Contains(e.Sources["api"], a.Login) {
				a.Errors = append(a.Errors, fmt.Sprintf("repository %d renamed during scan", id))
			}
		}
		for _, id := range ambiguousIDs {
			if slices.Contains(index[id].Sources["api"], a.Login) {
				a.Errors = append(a.Errors, fmt.Sprintf("repository %d shares a name with another ID", id))
			}
		}
		slices.Sort(a.Errors)
		plan.Partial = plan.Partial || len(a.Errors) > 0
	}
	return plan
}
