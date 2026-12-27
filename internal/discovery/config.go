package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strings"
)

type Config struct {
	Profiles []Profile `json:"profiles"`
}
type Profile struct {
	Login    string   `json:"login"`
	Mode     string   `json:"mode"`
	Env      string   `json:"token_env"`
	GH       bool     `json:"gh"`
	Expected []string `json:"organizations"`
	Include  []string `json:"include"`
	Exclude  []string `json:"exclude"`
	Outside  bool     `json:"outside_collaborators"`
}

var LoginPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]{0,38}$")
var envPattern = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

func Read(r io.Reader) (Config, error) {
	var cfg Config
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	invalid := fmt.Errorf("invalid profile configuration")
	if d.Decode(&cfg) != nil || d.Decode(new(any)) != io.EOF || len(cfg.Profiles) == 0 {
		return Config{}, invalid
	}
	seen := map[string]bool{}
	for _, p := range cfg.Profiles {
		key := strings.ToLower(p.Login)
		if !LoginPattern.MatchString(p.Login) || seen[key] {
			return Config{}, invalid
		}
		seen[key] = true
		switch p.Mode {
		case "auth":
			if p.GH == (p.Env != "") || p.Env != "" && !envPattern.MatchString(p.Env) {
				return Config{}, invalid
			}
		case "public":
			if p.GH || p.Env != "" || p.Outside {
				return Config{}, invalid
			}
		default:
			return Config{}, invalid
		}
		for _, org := range p.Expected {
			if !LoginPattern.MatchString(org) {
				return Config{}, invalid
			}
		}
		for _, list := range [][]string{p.Include, p.Exclude} {
			for _, pattern := range list {
				if _, err := path.Match(pattern, ""); err != nil || strings.Count(pattern, "/") != 1 {
					return Config{}, invalid
				}
			}
		}
	}
	return cfg, nil
}

func (p Profile) token(ctx context.Context) string {
	if p.Mode != "auth" {
		return ""
	}
	if !p.GH {
		return os.Getenv(p.Env)
	}
	cmd := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com", "--user", p.Login)
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1"}
	if dir := os.Getenv("GH_CONFIG_DIR"); dir != "" {
		cmd.Env = append(cmd.Env, "GH_CONFIG_DIR="+dir)
	}
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func Matches(pattern, name string) bool {
	ok, _ := path.Match(strings.ToLower(pattern), strings.ToLower(name))
	return ok
}
func (p Profile) Filter(name string) string {
	for _, s := range p.Exclude {
		if Matches(s, name) {
			return "excluded"
		}
	}
	for _, s := range p.Include {
		if Matches(s, name) {
			return ""
		}
	}
	if len(p.Include) > 0 {
		return "outside include"
	}
	return ""
}
