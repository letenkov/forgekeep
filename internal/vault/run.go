// Package vault coordinates immutable runs and a shared disposable mirror cache.
package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/letenkov/forgekeep/internal/export"
	"github.com/letenkov/forgekeep/internal/github"
	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

type Options struct {
	Extras           plan.Extras
	HTTP             *http.Client
	Metadata         bool
	Previous         string
	Plan, Vault, Run string
	Workers          int
	Resolve          Resolver
	Output           io.Writer
	Warnings         io.Writer
}

type run struct {
	root, path, hash string
	plan             plan.Plan
	previous         map[int64]plan.Account
	Options
}

func (v *run) objects() string { return filepath.Join(v.root, "objects", "sha256") }

func Execute(ctx context.Context, opt Options) error {
	if opt.Workers == 0 {
		opt.Workers = 2
	}
	if opt.Workers < 1 || opt.Workers > 16 {
		return errors.New("workers must be 1..16")
	}
	if opt.Output == nil {
		opt.Output = io.Discard
	}
	v := run{Options: opt}
	var err error
	if opt.Run != "" {
		v.path, err = filepath.Abs(opt.Run)
		v.root = filepath.Dir(filepath.Dir(v.path))
		if err != nil || filepath.Base(filepath.Dir(v.path)) != "runs" || !dirOK(v.path) {
			return errors.New("invalid run")
		}
	} else {
		if opt.Vault == "" || opt.Resolve == nil {
			return errors.New("vault and source required")
		}
		v.root, err = filepath.Abs(opt.Vault)
		if err != nil {
			return err
		}
		if err = read(opt.Plan, &v.plan); err != nil {
			return errors.New("cannot read plan")
		}
		v.plan.Extras = nil
		if opt.Extras.Enabled() {
			v.plan.Extras = &opt.Extras
		}
		v.plan.Metadata = opt.Metadata || opt.Previous != ""
		v.plan.Previous = ""
		if opt.Previous != "" {
			base, err := filepath.Abs(opt.Previous)
			if err != nil || filepath.Dir(base) != filepath.Join(v.root, "runs") {
				return errors.New("previous run must be in this vault")
			}
			v.plan.Previous = filepath.Base(base)
		}
		if err = validate(v.plan); err != nil {
			return err
		}
		if err = os.MkdirAll(v.root, 0700); err != nil {
			return err
		}
	}
	if !dirOK(v.root) {
		return errors.New("invalid vault")
	}
	if opt.Resolve != nil {
		unlock, err := lock(filepath.Join(v.root, ".lock"))
		if err != nil {
			return err
		}
		defer unlock()
	}
	format := filepath.Join(v.root, "format.json")
	const version = `{"version":1}`
	if opt.Run == "" {
		if _, err = os.Lstat(format); os.IsNotExist(err) {
			if err = put(format, []byte(version)); err != nil {
				return err
			}
		}
	}
	if !same(format, []byte(version)) {
		return errors.New("unknown vault format")
	}
	runs := filepath.Join(v.root, "runs")
	if opt.Run == "" {
		if err = os.MkdirAll(runs, 0700); err != nil {
			return err
		}
		if !dirOK(runs) {
			return errors.New("unsafe runs directory")
		}
		v.path, err = os.MkdirTemp(runs, time.Now().UTC().Format("20060102T150405Z-"))
		if err != nil {
			return err
		}
		if err = gitstore.WriteJSON(filepath.Join(v.path, "plan.json"), v.plan); err != nil {
			return err
		}
	}
	if !dirOK(runs) {
		return errors.New("unsafe runs directory")
	}
	planFile := filepath.Join(v.path, "plan.json")
	v.hash, _, err = gitstore.Digest(planFile)
	if err != nil {
		return err
	}
	pin := filepath.Join(v.path, "plan.sha256")
	if opt.Run == "" {
		if err = put(pin, []byte(v.hash)); err != nil {
			return err
		}
	} else if !same(pin, []byte(v.hash)) || read(planFile, &v.plan) != nil {
		return errors.New("plan changed")
	}
	if err = validate(v.plan); err != nil {
		return err
	}
	if _, err = fmt.Fprintln(opt.Output, v.path); err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(v.path, "COMPLETE")); opt.Resolve == nil || !os.IsNotExist(err) {
		return v.finish(ctx, true)
	}
	if (v.plan.Metadata || v.plan.Extras != nil) && v.HTTP == nil {
		return errors.New("missing metadata client")
	}
	if v.plan.Previous != "" {
		if err := v.loadPrevious(ctx); err != nil {
			return err
		}
	}
	return v.backup(ctx)
}

type record struct {
	ID     int64     `json:"id"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
}

func (v *run) backup(ctx context.Context) error {
	for _, rel := range []string{"cache", "cache/github.com", "objects", "objects/sha256", "runs/" + filepath.Base(v.path) + "/repos"} {
		dir := filepath.Join(v.root, rel)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if !dirOK(dir) {
			return errors.New("unsafe vault path")
		}
	}
	journal := filepath.Join(v.path, "journal.jsonl")
	if st, err := os.Lstat(journal); err == nil && !st.Mode().IsRegular() {
		return errors.New("unsafe journal")
	}
	f, err := os.OpenFile(journal, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan *plan.Entry)
	records := make(chan record)
	var wg sync.WaitGroup
	for range min(v.Workers, len(v.plan.Repos)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range jobs {
				rec := record{ID: e.ID, Start: time.Now().UTC()}
				rec.State, rec.Reason = v.save(ctx, e)
				rec.End = time.Now().UTC()
				records <- rec
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, e := range v.plan.Repos {
			select {
			case jobs <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(records) }()
	enc := json.NewEncoder(f)
	failed := 0
	for rec := range records {
		if rec.State == "failed" {
			failed++
		}
		if err == nil {
			err = enc.Encode(rec)
		}
		if err == nil {
			err = f.Sync()
		}
		if err != nil {
			cancel()
		}
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failed != 0 {
		return fmt.Errorf("%d failed, check journal.jsonl", failed)
	}
	if v.plan.Extras != nil {
		if err := v.collect(ctx); err != nil {
			return err
		}
	}
	return v.finish(ctx, false)
}

func (v *run) save(ctx context.Context, e *plan.Entry) (string, string) {
	dst := v.repo(e.ID)
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		if _, err := v.check(e); err != nil {
			return "failed", "invalid existing snapshot"
		}
		return "verified", ""
	}
	login := e.Sources["git"][0]
	var profile plan.Account
	for _, a := range v.plan.Profiles {
		if a.Login == login {
			profile = a
			break
		}
	}
	source, err := v.Resolve(ctx, e, profile)
	if err != nil {
		return "failed", "source or identity unavailable"
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".partial-")
	if err != nil {
		return "failed", "cannot create staging directory"
	}
	defer os.RemoveAll(tmp)
	cache := filepath.Join(v.root, "cache", "github.com", strconv.FormatInt(e.ID, 10))
	if err = gitstore.Capture(ctx, source, cache, tmp, v.objects()); err != nil {
		if _, ok := err.(*os.PathError); ok {
			return "failed", "storage error"
		}
		return "failed", err.Error()
	}
	if v.plan.Metadata {
		if err := v.metadata(ctx, e, profile, source.Token, tmp); err != "" {
			return "failed", err
		}
	}
	item, err := v.inspect(tmp, e.ID)
	if err != nil {
		return "failed", "verification failed"
	}
	item.Profile = login
	if gitstore.WriteJSON(filepath.Join(tmp, "repo.json"), item) != nil || os.Rename(tmp, dst) != nil {
		return "failed", "cannot publish snapshot"
	}
	return "saved", ""
}

func (v *run) metadata(ctx context.Context, e *plan.Entry, profile plan.Account, token, tmp string) string {
	cfg := export.Options{Client: github.Client{HTTP: v.HTTP, Token: token}, Name: e.Name, ID: e.ID,
		Dir: filepath.Join(tmp, "metadata"), Objects: v.objects()}
	if prior, ok := v.previous[e.ID]; ok && prior.Login == profile.Login && prior.Mode == profile.Mode &&
		prior.Env == profile.Env && prior.GH == profile.GH {
		cfg.Previous = filepath.Join(v.root, "runs", v.plan.Previous, "repos", strconv.FormatInt(e.ID, 10), "metadata")
	}
	if err := export.Capture(ctx, cfg); err != nil {
		partial, createErr := os.MkdirTemp(v.path, fmt.Sprintf("partial-%d-", e.ID))
		if createErr != nil || os.Rename(cfg.Dir, filepath.Join(partial, "metadata")) != nil {
			return "metadata storage failure"
		}
		return "metadata incomplete: " + filepath.Base(partial)
	}
	return ""
}

func (v *run) loadPrevious(ctx context.Context) error {
	name := v.plan.Previous
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return errors.New("invalid previous run")
	}
	path := filepath.Join(v.root, "runs", name)
	if err := Execute(ctx, Options{Run: path}); err != nil {
		return fmt.Errorf("previous run: %w", err)
	}
	var old plan.Plan
	if read(filepath.Join(path, "plan.json"), &old) != nil || !old.Metadata {
		return errors.New("previous run has no metadata")
	}
	v.previous = map[int64]plan.Account{}
	profiles := map[string]plan.Account{}
	for _, a := range old.Profiles {
		profiles[a.Login] = a
	}
	for _, e := range old.Repos {
		v.previous[e.ID] = profiles[e.Sources["git"][0]]
	}
	return nil
}
