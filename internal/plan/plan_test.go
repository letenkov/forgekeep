package plan

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/letenkov/forgekeep/internal/discovery"
)

type fixture struct{ reverse bool }

func (f fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	res := &http.Response{Header: http.Header{}, StatusCode: 200}
	items := []string{}
	switch r.URL.Path {
	case "/users/alpha/repos":
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		for i := (page-1)*100 + 1; i <= min(page*100, 1203); i++ {
			id := i
			if f.reverse {
				id = 1204 - i
			}
			items = append(items, fmt.Sprintf(`{"id":%d,"full_name":"alpha/r%d","size":1}`, id, id))
		}
		if page < 13 {
			res.Header.Set("Link", fmt.Sprintf(`<https://api.github.com/users/alpha/repos?page=%d>; rel="next"`, page+1))
		}
	case "/users/beta/repos":
		items = append(items, `{"id":1205,"full_name":"beta/r1","fork":true,"archived":true,"visibility":"internal","private":true}`)
	case "/users/alpha/orgs", "/users/beta/orgs":
		items = append(items, `{"login":"empty"}`, `{"login":"common"}`)
	case "/orgs/common/repos":
		items = append(items, `{"id":1204,"full_name":"common/r1","size":1}`)
	case "/orgs/empty/repos":
	default:
		panic(r.URL.Path)
	}
	res.Body = io.NopCloser(strings.NewReader("[" + strings.Join(items, ",") + "]"))
	return res, nil
}
func TestExactSet(t *testing.T) {
	cfg := discovery.Config{Profiles: []discovery.Profile{
		{Login: "alpha", Mode: "public"}, {Login: "beta", Mode: "public"},
	}}
	build := func(reverse bool) Plan {
		return Build(t.Context(), &http.Client{Transport: fixture{reverse: reverse}}, cfg)
	}
	p := build(false)
	if p.Partial || p.Unique != 1205 || len(p.Repos) != 1205 || p.Archived != 1 || p.Forks != 1 || p.Internal != 1 ||
		p.GitKiB != 1204 || len(p.Repos[1203].Sources["api"]) != 2 || p.Unknown != 1 || !reflect.DeepEqual(p, build(true)) {
		t.Fatal("inconsistent plan")
	}
	for i, e := range p.Repos {
		if e.ID != int64(i+1) {
			t.Fatalf("missing ID %d", i+1)
		}
	}
	if !p.Profiles[0].Organizations["empty"].Membership || p.Profiles[0].Organizations["empty"].Unique != 0 {
		t.Fatal("empty org")
	}
}
func TestSharedAndRenamed(t *testing.T) {
	cfg := discovery.Config{Profiles: []discovery.Profile{
		{Login: "alpha", Expected: []string{"team"}}, {Login: "beta", Expected: []string{"team"}},
	}}
	p := Build(t.Context(), &http.Client{Transport: shared{}}, cfg)
	if !p.Partial || p.Unique != 1206 || p.Repos[1205].Name != "team/new" ||
		!slices.Equal(p.Repos[1205].Sources["git"], []string{"alpha", "beta"}) {
		t.Fatal("rename or overlap")
	}
	b, _ := json.Marshal(p.Profiles[0].Errors)
	if !strings.Contains(string(b), "renamed") {
		t.Fatal(string(b))
	}
}

type shared struct{}

func (shared) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/orgs/team/repos" {
		return fixture{}.RoundTrip(r)
	}
	body := `[{"id":1206,"full_name":"team/old"},{"id":1206,"full_name":"team/new","updated_at":"2026-01-01T00:00:00Z"}]`
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

type reusedName struct{}

func (reusedName) RoundTrip(req *http.Request) (*http.Response, error) {
	body := "[]"
	if strings.HasSuffix(req.URL.Path, "/repos") {
		body = `[{"id":11,"full_name":"sample/name"},{"id":12,"full_name":"Sample/Name"}]`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestAmbiguousSelection(t *testing.T) {
	cfg := discovery.Config{Profiles: []discovery.Profile{{Login: "sample", Mode: "public"}}}
	p := Build(t.Context(), &http.Client{Transport: reusedName{}}, cfg)
	if !p.Partial || p.Unique != 2 || len(p.Profiles[0].Errors) != 2 {
		t.Fatal("expected partial plan with both IDs")
	}
}
