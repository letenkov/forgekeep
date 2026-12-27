package discovery

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestConfiguration(t *testing.T) {
	f, err := os.Open("../../examples/profiles.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, err := Read(f)
	if err != nil || cfg.Profiles[0].Filter("SAMPLE-team/Scratch") != "excluded" ||
		cfg.Profiles[0].Filter("sample-team/other") != "" {
		t.Fatal("invalid example")
	}
	for _, p := range []string{
		`{"login":"a","mode":"public","token":"unsafe"}`,
		`{"login":"a","mode":"auth","gh":true,"token_env":"TOKEN"}`,
		`{"login":"a","mode":"auth"}`,
		`{"login":"a","mode":"public","organizations":["../x"]}`,
	} {
		if _, err := Read(strings.NewReader(`{"profiles":[` + p + `]}`)); err == nil {
			t.Fatal("accepted invalid profile")
		}
	}
}

func TestGHProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
test "$*" = "auth token --hostname github.com --user sample" || exit 1
test -z "$GH_TOKEN" || exit 1
echo fixture
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GH_TOKEN", "unrelated")
	p := Profile{Mode: "auth", Login: "sample", GH: true}
	if p.Token(t.Context()) != "fixture" {
		t.Fatal("profile selection failed")
	}
}
