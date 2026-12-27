package export

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var imagePath = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(/[a-z0-9][a-z0-9._-]*)*$`)
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (s *session) packages(base, owner string) {
	e := s.Plan.Extras
	if base == "/users/"+s.profile && s.client.Token != "" {
		base = "/user"
	}
	remaining := e.Images
	if remaining > 0 {
		s.row("images")
	}
	for _, kind := range []string{"container", "npm", "maven", "nuget", "rubygems", "docker"} {
		limit := e.Packages
		if kind == "container" {
			limit = max(limit, e.Images)
		}
		if limit == 0 {
			continue
		}
		key := "packages_" + kind
		pkgs := s.list(key, base+"/packages?package_type="+kind, "", limit)
		for _, pkg := range pkgs {
			name := pkg.str("name")
			if name == "" || name == "." || name == ".." {
				s.gap(key, "failed")
				continue
			}
			path := base + "/packages/" + kind + "/" + url.PathEscape(name) + "/versions"
			versions := s.list(key+"_versions", path, pkg.str("id"), limit)
			if kind == "npm" {
				s.npm(owner, name, versions)
				continue
			}
			if kind != "container" {
				s.gap(key+"_files", "unsupported")
				continue
			}
			if e.Images == 0 {
				s.gap("images", "excluded")
				continue
			}
			image := strings.ToLower(owner + "/" + name)
			if !imagePath.MatchString(image) {
				s.gap("images", "unsupported")
				continue
			}
			for _, v := range versions {
				if remaining == 0 {
					s.gap("images", "limited")
					break
				}
				remaining--
				s.image(image, v.str("name"))
			}
		}
	}
}

const media = "application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, " +
	"application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json"

func (s *session) image(name, digest string) {
	if !digestPattern.MatchString(digest) {
		s.gap("images", "unsupported")
		return
	}
	auth := ""
	if s.client.Token != "" {
		auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(s.profile+":"+s.client.Token))
	}
	endpoint := "https://ghcr.io/token?service=ghcr.io&scope=" + url.QueryEscape("repository:"+name+":pull")
	res, err := s.fetch(endpoint, auth, "application/json")
	if !s.response("images", res, err) {
		return
	}
	defer res.Body.Close()
	var access struct {
		Token string `json:"token"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&access) != nil || access.Token == "" {
		s.gap("images", "failed")
		return
	}
	image := registry{session: s, base: "https://ghcr.io/v2/" + name, auth: bearer(access.Token), seen: map[string]bool{}}
	if image.manifest(digest, 0) {
		s.save("images", name, record{"digest": digest})
	} else {
		s.gap("images", "incomplete")
	}
}

type registry struct {
	*session
	base, auth string
	seen       map[string]bool
}

type descriptor struct {
	Digest string `json:"digest"`
}

func (r *registry) manifest(digest string, depth int) bool {
	if !digestPattern.MatchString(digest) || depth > 5 || len(r.seen) >= 1000 {
		r.gap("manifests", "failed")
		return false
	}
	if r.seen[digest] {
		return true
	}
	r.seen[digest] = true
	sum := r.binary(download{kind: "manifests", parent: digest, endpoint: r.base + "/manifests/" + digest,
		auth: r.auth, digest: digest, accept: media})
	if sum == "" {
		return false
	}
	var m struct {
		Manifests []descriptor `json:"manifests"`
		Config    descriptor   `json:"config"`
		Layers    []descriptor `json:"layers"`
	}
	f, err := os.Open(filepath.Join(r.Objects, sum[:2], sum))
	if err != nil {
		r.gap("manifests", "failed")
		return false
	}
	defer f.Close()
	if json.NewDecoder(io.LimitReader(f, 8<<20)).Decode(&m) != nil {
		r.gap("manifests", "failed")
		return false
	}
	if len(m.Manifests) > 0 {
		for _, child := range m.Manifests {
			if !r.manifest(child.Digest, depth+1) {
				return false
			}
		}
		return true
	}
	for _, b := range append([]descriptor{m.Config}, m.Layers...) {
		if !digestPattern.MatchString(b.Digest) {
			r.gap("blobs", "failed")
			return false
		}
		if r.binary(download{kind: "blobs", parent: digest, endpoint: r.base + "/blobs/" + b.Digest,
			auth: r.auth, digest: b.Digest, accept: "application/octet-stream"}) == "" {
			return false
		}
	}
	return true
}

// Use the registry's integrity value, never a URL from a repository file.
func (s *session) npm(owner, name string, versions []record) {
	scope := "@" + strings.ToLower(owner) + "/"
	name = strings.TrimPrefix(strings.ToLower(name), scope)
	if !safePart(name) {
		s.gap("npm_files", "unsupported")
		return
	}
	auth := bearer(s.client.Token)
	endpoint := "https://npm.pkg.github.com/@" + url.PathEscape(strings.ToLower(owner)) + "%2f" + url.PathEscape(name)
	res, err := s.fetch(endpoint, auth, "application/json")
	if !s.response("npm_files", res, err) {
		return
	}
	defer res.Body.Close()
	var doc struct {
		Versions map[string]struct {
			Dist struct{ Tarball, Integrity string }
		}
	}
	if json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&doc) != nil {
		s.gap("npm_files", "failed")
		return
	}
	for _, v := range versions {
		dist := doc.Versions[v.str("name")].Dist
		u, err := url.Parse(dist.Tarball)
		if err != nil || u.Scheme != "https" || u.Host != "npm.pkg.github.com" || u.User != nil ||
			!strings.HasPrefix(dist.Integrity, "sha512-") {
			s.gap("npm_files", "unsupported")
			continue
		}
		s.binary(download{kind: "npm_files", parent: v.str("id"), endpoint: dist.Tarball,
			auth: auth, digest: dist.Integrity, accept: "application/octet-stream"})
	}
}
