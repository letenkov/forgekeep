package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestInventory(t *testing.T) {
	t.Parallel()
	h := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Method != "GET" {
			t.Fatal("unexpected credentials or method")
		}
		switch r.URL.Path {
		case "/users/alice/repos":
			if r.URL.Query().Get("page") == "2" {
				return response(200, `[{"id":101,"full_name":"alice/extra"}]`)
			}
			items := []string{}
			for i := 1; i <= 100; i++ {
				items = append(items, fmt.Sprintf(`{"id":%d,"full_name":"alice/r%d"}`, i, i))
			}
			return response(200, "["+strings.Join(items, ",")+"]")
		case "/users/bob/repos":
			return response(403, "denied")
		case "/users/alice/orgs", "/users/bob/orgs":
			return response(200, `[{"login":"team"}]`)
		case "/orgs/team/repos":
			return response(200, `[{"id":102,"full_name":"team/r","fork":true,"archived":true}]`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil, nil
		}
	})}
	var buf bytes.Buffer
	if run([]string{"inventory", "public", "alice", "bob"}, h, &buf) != 2 {
		t.Fatal("expected partial inventory")
	}
	var got report
	if json.Unmarshal(buf.Bytes(), &got) != nil || len(got.Repos) != 102 || len(got.Accounts[1].Errors) != 1 {
		t.Fatal("bad inventory")
	}
	last := got.Repos[101]
	if len(last.Seen) != 2 || !last.Fork || !last.Archived {
		t.Fatal(last)
	}
}

func TestIdentity(t *testing.T) {
	t.Setenv("FORGEKEEP_TOKEN_ALICE", "fake-value")
	h := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/user" || r.Header.Get("Authorization") != "Bearer fake-value" {
			t.Fatal("unexpected request")
		}
		return response(200, `{"login":"bob"}`)
	})}
	var buf bytes.Buffer
	if run([]string{"inventory", "auth", "alice"}, h, &buf) != 2 || strings.Contains(buf.String(), "fake-value") {
		t.Fatal("identity check failed")
	}
}

func TestUnsafeSnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	input := dir + "/inventory"
	raw := `{"schema":1,"accounts":[{}],"repositories":[{"id":1,"full_name":"a/../bad"}]}`
	if err := os.WriteFile(input, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if snapshot([]string{input, dir + "/out"}, io.Discard) == nil {
		t.Fatal("unsafe name accepted")
	}
}
