package export

import (
	"fmt"
	"strconv"
	"strings"
)

func (s *session) actions(base string) {
	e := s.Plan.Extras
	for kind, n := range map[string]int{"runs": e.Runs, "logs": e.Logs, "artifacts": e.Artifacts, "pages_build": e.Pages} {
		if n == 0 {
			s.gap(kind, "excluded")
		} else {
			s.row(kind)
		}
	}
	if e.Pages > 0 && !e.Accounts {
		s.one("pages_source", base+"/pages", "")
	}
	if n := max(e.Runs, e.Logs); n > 0 {
		s.actionPages(base+"/actions/runs", "runs", n, func(r record, i int) {
			id := r.str("id")
			if i < e.Runs {
				s.save("runs", "", r)
			}
			if i < e.Logs {
				s.actionFile("logs", id, base+"/actions/runs/"+id+"/logs", "")
			}
		})
	}
	if e.Artifacts > 0 {
		s.artifacts(base, "artifacts", e.Artifacts, "")
	}
	if e.Pages > 0 {
		s.artifacts(base, "pages_build", e.Pages, "?name=github-pages")
	}
}

func (s *session) artifacts(base, kind string, limit int, filter string) {
	s.actionPages(base+"/actions/artifacts"+filter, kind, limit, func(r record, i int) {
		id := r.str("id")
		if kind == "pages_build" && r.str("name") != "github-pages" {
			s.gap(kind, "failed")
			return
		}
		s.save(kind+"_index", "", r)
		if r["expired"] == true {
			s.gap(kind, "expired")
			return
		}
		s.actionFile(kind, id, base+"/actions/artifacts/"+id+"/zip", r.str("digest"))
	})
}

func (s *session) actionFile(kind, id, path, digest string) {
	s.binary(download{kind: kind, parent: id, endpoint: "https://api.github.com" + path,
		auth: bearer(s.client.Token), digest: digest, accept: "application/vnd.github+json", zip: true})
}

func (s *session) actionPages(path, key string, limit int, visit func(record, int)) {
	kinds := []string{key}
	suffix := "?"
	if strings.Contains(path, "?") {
		suffix = "&"
	}
	if key == "runs" {
		kinds = []string{}
		if s.Plan.Extras.Runs > 0 {
			kinds = append(kinds, "runs")
		}
		if s.Plan.Extras.Logs > 0 {
			kinds = append(kinds, "logs")
		}
	}
	seen := make(map[int64]bool)
	count, total := 0, -1
	for page := 1; count < limit; page++ {
		var data struct {
			Runs      []record `json:"workflow_runs"`
			Artifacts []record `json:"artifacts"`
			Total     *int     `json:"total_count"`
		}
		target := fmt.Sprintf("%s%sper_page=100&page=%d", path, suffix, page)
		_, err := s.client.Get(s.ctx, target, &data)
		if err != nil {
			for _, k := range kinds {
				s.problem(k, err)
			}
			return
		}
		rows := data.Artifacts
		if key == "runs" {
			rows = data.Runs
		}
		if total < 0 && data.Total != nil {
			total = *data.Total
		}
		if data.Total == nil || *data.Total != total || rows == nil ||
			count+len(rows) > total || len(rows) == 0 && count < total {
			for _, k := range kinds {
				s.gap(k, "failed")
			}
			return
		}
		for _, r := range rows {
			if count >= limit {
				break
			}
			id, err := strconv.ParseInt(r.str("id"), 10, 64)
			if err != nil || id <= 0 || seen[id] {
				for _, k := range kinds {
					s.gap(k, "failed")
				}
				return
			}
			seen[id] = true
			visit(r, count)
			count++
		}
		if count >= total || count >= limit {
			for _, k := range kinds {
				cap := limit
				if k == "runs" {
					cap = s.Plan.Extras.Runs
				}
				if k == "logs" {
					cap = s.Plan.Extras.Logs
				}
				if total > cap {
					s.gap(k, "limited")
				}
			}
			return
		}
	}
}
