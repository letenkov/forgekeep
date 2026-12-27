// Forgekeep inventories GitHub repositories visible to one or more accounts.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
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
type client struct {
	http  *http.Client
	token string
}

var loginPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]{0,38}$")

func (c client) get(path string, out any) error {
	req, err := http.NewRequestWithContext(context.Background(), "GET", "https://api.github.com"+path, nil)
	if err != nil {
		return fmt.Errorf("invalid request")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("network error")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out) != nil {
		return fmt.Errorf("invalid JSON")
	}
	return nil
}

func pages[T any](c client, path string, visit func(T) error) error {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page := 1; page <= 10000; page++ {
		batch := []T{}
		url := fmt.Sprintf("%s%sper_page=100&page=%d", path, sep, page)
		if err := c.get(url, &batch); err != nil {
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
		if len(batch) < 100 {
			return nil
		}
	}
	return fmt.Errorf("pagination limit")
}

type identity struct{ Login string }

func (a *account) record(err error) {
	if err != nil {
		a.Errors = append(a.Errors, err.Error())
	}
}
func (a *account) scan(c client, auth bool, index map[int64]*repository) {
	base := "/users/" + a.Login
	repos := base + "/repos?type=owner&sort=full_name"
	if auth {
		if c.token == "" {
			a.record(fmt.Errorf("missing token"))
			return
		}
		var me identity
		if err := c.get("/user", &me); err != nil {
			a.record(err)
			return
		}
		if !strings.EqualFold(me.Login, a.Login) {
			a.record(fmt.Errorf("token identity mismatch"))
			return
		}
		base = "/user"
		repos = "/user/repos?affiliation=owner,organization_member&sort=full_name"
	}
	add := func(r repository) error {
		parts := strings.Split(r.Name, "/")
		if r.ID <= 0 || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("invalid repository")
		}
		old := index[r.ID]
		if old == nil {
			r.Seen = []string{a.Login}
			index[r.ID] = &r
			return nil
		}
		if old.Name != r.Name {
			return fmt.Errorf("repository renamed during scan")
		}
		if !slices.Contains(old.Seen, a.Login) {
			old.Seen = append(old.Seen, a.Login)
		}
		return nil
	}
	a.record(pages(c, repos, add))
	a.record(pages(c, base+"/orgs", func(org identity) error {
		if !loginPattern.MatchString(org.Login) {
			return fmt.Errorf("invalid organization")
		}
		if !slices.Contains(a.Organizations, org.Login) {
			a.Organizations = append(a.Organizations, org.Login)
		}
		return nil
	}))
	for _, org := range a.Organizations {
		a.record(pages(c, "/orgs/"+org+"/repos?type=all&sort=full_name", add))
	}
}

func run(args []string, h *http.Client, w io.Writer) int {
	if len(args) < 3 || args[0] != "inventory" || (args[1] != "public" && args[1] != "auth") {
		return 1
	}
	r := report{Schema: 1, Mode: args[1], Accounts: []account{}, Repos: []*repository{}}
	index := map[int64]*repository{}
	status := 0
	for _, login := range args[2:] {
		if !loginPattern.MatchString(login) {
			return 1
		}
		a := account{Login: login, Organizations: []string{}, Errors: []string{}}
		c := client{http: h}
		if r.Mode == "auth" {
			c.token = os.Getenv("FORGEKEEP_TOKEN_" + strings.ToUpper(strings.ReplaceAll(login, "-", "_")))
		}
		a.scan(c, r.Mode == "auth", index)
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
	if status == 1 {
		fmt.Fprintln(os.Stderr, "Usage: forgekeep inventory public|auth LOGIN [LOGIN ...] (check output permissions)")
	}
	if status == 2 {
		fmt.Fprintln(os.Stderr, "Partial inventory. Check accounts[].errors.")
	}
	os.Exit(status)
}
