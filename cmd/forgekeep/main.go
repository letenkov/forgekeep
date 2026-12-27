// Forgekeep inventories GitHub repositories visible to one or more accounts.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/letenkov/forgekeep/internal/discovery"
)

type repository struct {
	ID       int64    `json:"id"`
	Name     string   `json:"full_name"`
	Private  bool     `json:"private"`
	Fork     bool     `json:"fork"`
	Archived bool     `json:"archived"`
	Seen     []string `json:"seen_by"`
}
type account struct {
	Login         string   `json:"login"`
	Organizations []string `json:"organizations"`
	Errors        []string `json:"errors"`
}
type report struct {
	Schema   int           `json:"schema"`
	Mode     string        `json:"mode"`
	Accounts []account     `json:"accounts"`
	Repos    []*repository `json:"repositories"`
}

func run(args []string, h *http.Client, w io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if len(args) > 0 && archiveCommand(args[0]) {
		return archive(ctx, args, h, w)
	}
	if len(args) > 0 && (args[0] == "doctor" || args[0] == "plan") {
		return planning(ctx, args, h, w)
	}
	if len(args) < 3 || args[0] != "inventory" || (args[1] != "public" && args[1] != "auth") {
		return 1
	}
	r := report{Schema: 1, Mode: args[1], Accounts: []account{}, Repos: []*repository{}}
	index := map[int64]*repository{}
	status := 0
	for _, login := range args[2:] {
		if !discovery.LoginPattern.MatchString(login) {
			return 1
		}
		a := account{Login: login, Organizations: []string{}, Errors: []string{}}
		p := discovery.Profile{Login: login, Mode: r.Mode, Env: "FORGEKEEP_TOKEN_" + strings.ToUpper(strings.ReplaceAll(login, "-", "_"))}
		result := discovery.Scan(ctx, h, p)
		a.Organizations = result.Memberships
		a.Errors = result.Errors
		for _, repo := range result.Repos {
			old := index[repo.ID]
			if old == nil {
				index[repo.ID] = &repository{ID: repo.ID, Name: repo.Name, Private: repo.Private, Fork: repo.Fork, Archived: repo.Archived, Seen: []string{login}}
			} else if old.Name != repo.Name {
				a.Errors = append(a.Errors, "repository renamed during scan")
			} else if !slices.Contains(old.Seen, login) {
				old.Seen = append(old.Seen, login)
			}
		}
		if len(a.Errors) > 0 {
			status = 2
		}
		r.Accounts = append(r.Accounts, a)
	}
	for _, repo := range index {
		r.Repos = append(r.Repos, repo)
	}
	sort.Slice(r.Repos, func(i, j int) bool { return r.Repos[i].ID < r.Repos[j].ID })
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if enc.Encode(r) != nil {
		return 1
	}
	return status
}
func archiveCommand(name string) bool {
	switch name {
	case "backup", "resume", "verify", "restore", "compare":
		return true
	}
	return false
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "snapshot" {
		if err := snapshot(os.Args[2:], os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	h := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	status := run(os.Args[1:], h, os.Stdout)
	if len(os.Args) > 1 && archiveCommand(os.Args[1]) {
		if status == 1 {
			fmt.Fprintln(os.Stderr, `Usage: forgekeep backup --plan FILE --vault DIR [--workers N]
  [--metadata] [--incremental RUN] [--accounts] [--orgs LIST]
  [--runs N] [--logs N] [--artifacts N] [--packages N] [--images N] [--pages N] [--max-bytes N]
  forgekeep resume RUN | verify RUN
  forgekeep restore RUN --repo OWNER/NAME --to NEW_DIR
  forgekeep compare OLD_RUN NEW_RUN`)
		}
		os.Exit(status)
	}
	if len(os.Args) > 1 && (os.Args[1] == "doctor" || os.Args[1] == "plan") {
		if status == 1 {
			fmt.Fprintln(os.Stderr, "Usage: forgekeep doctor --config FILE | plan --config FILE --out NEW_FILE (check configuration and permissions)")
		}
		os.Exit(status)
	}
	if status == 1 {
		fmt.Fprintln(os.Stderr, "Usage: forgekeep inventory public|auth LOGIN [LOGIN ...] (check output permissions)")
	}
	if status == 2 {
		fmt.Fprintln(os.Stderr, "Partial inventory. Check accounts[].errors.")
	}
	os.Exit(status)
}
