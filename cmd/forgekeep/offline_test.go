package main

import (
	"io"
	"net/http"
	"testing"
)

func TestOfflineUsage(t *testing.T) {
	h := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected network request")
		return nil, nil
	})}
	for _, args := range [][]string{{"restore"}, {"restore", "run", "--repo", "sample/name"}, {"compare", "run"}} {
		if run(args, h, io.Discard) != 1 {
			t.Fatalf("expected usage failure for %v", args)
		}
	}
}
