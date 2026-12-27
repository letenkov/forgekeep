//go:build stress

package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

// Each ID has an independent cache and snapshot, but shares a local Git source.
func stressPlan(t *testing.T, n int) (Options, string) {
	t.Helper()
	opt, src := setup(t)
	var p plan.Plan
	if err := read(opt.Plan, &p); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= n; i++ {
		e := *p.Repos[0]
		e.ID = int64(i)
		e.Name = fmt.Sprintf("test/repo-%d", i)
		p.Repos = append(p.Repos, &e)
	}
	p.Unique = n
	p.Profiles[0].Unique = n
	if err := gitstore.WriteJSON(opt.Plan, p); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 64<<10)
	rand.NewChaCha8([32]byte{1}).Read(data)
	if err := os.WriteFile(filepath.Join(src, "data"), data, 0600); err != nil {
		t.Fatal(err)
	}
	git(t, src, "add", "data")
	git(t, src, "commit", "-m", "initial")
	return opt, src
}

func TestStressLoad(t *testing.T) {
	const count = 1000
	opt, _ := stressPlan(t, count)
	opt.Workers = 2
	start := time.Now()
	path := execute(t, opt, true)
	elapsed := time.Since(start)
	start = time.Now()
	execute(t, Options{Run: path}, true)
	verification := time.Since(start)
	var m manifest
	if err := read(filepath.Join(path, "manifest.json"), &m); err != nil || len(m.Repos) != count {
		t.Fatal("incomplete manifest")
	}
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	t.Logf("IDs=%d workers=%d backup=%s verify=%s peak_process_RSS_KiB=%d",
		count, opt.Workers, elapsed.Round(time.Millisecond), verification.Round(time.Millisecond), usage.Maxrss)
	for _, dir := range []string{opt.Vault, filepath.Join(opt.Vault, "cache"), path} {
		size, err := diskKiB(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s allocated_KiB=%d", filepath.Base(dir), size)
	}
}

func diskKiB(dir string) (int64, error) {
	var blocks int64
	err := filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil {
			blocks += info.Sys().(*syscall.Stat_t).Blocks
		}
		return err
	})
	return blocks / 2, err
}

func TestStressRecovery(t *testing.T) {
	// Never create pressure on a host filesystem. The runner mounts an empty
	// disposable 16 MiB tmpfs at this path, separate from the Git source.
	const (
		mount      = "/forgekeep-faults"
		tmpfsMagic = 0x01021994
		capacity   = 16 << 20
	)
	var fs syscall.Statfs_t
	if err := syscall.Statfs(mount, &fs); err != nil || fs.Type != tmpfsMagic ||
		fs.Blocks*uint64(fs.Bsize) != capacity || fs.Bavail != fs.Blocks {
		t.Fatal("expected an empty 16 MiB tmpfs, use scripts/stress.sh")
	}
	scratch, err := os.MkdirTemp(mount, "stress-")
	if err != nil {
		t.Fatal(err)
	}
	opt, src := stressPlan(t, 2)
	opt.Vault = filepath.Join(scratch, "vault")
	opt.Workers = 1
	previous := execute(t, opt, true)
	marker, err := os.ReadFile(filepath.Join(previous, "COMPLETE"))
	if err != nil {
		t.Fatal(err)
	}
	original := git(t, src, "rev-parse", "HEAD")
	for _, fault := range []string{"interrupt", "full"} {
		if !t.Run(fault, func(t *testing.T) {
			git(t, src, "commit", "--allow-empty", "-m", fault)
			opts := opt
			var out bytes.Buffer
			opts.Output = &out
			ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt)
			defer stop()
			var injected bool
			filler := filepath.Join(scratch, "filler")
			opts.Resolve = func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
				if e.ID == 2 {
					if fault == "interrupt" {
						if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
							return gitstore.Source{}, err
						}
						select {
						case <-ctx.Done():
							injected = true
						case <-time.After(5 * time.Second):
							return gitstore.Source{}, errors.New("interrupt not received")
						}
					} else {
						err := os.WriteFile(filler, make([]byte, capacity), 0600)
						injected = errors.Is(err, syscall.ENOSPC)
					}
				}
				return opt.Resolve(ctx, e, a)
			}
			err := Execute(ctx, opts)
			if !injected || err == nil || (fault == "interrupt" && !errors.Is(err, context.Canceled)) {
				t.Fatalf("fault not detected: %v", err)
			}
			path := strings.TrimSpace(out.String())
			if !dirOK(filepath.Join(path, "repos", "1")) {
				t.Fatal("first repository was not saved before fault")
			}
			if _, err := os.Lstat(filepath.Join(path, "COMPLETE")); !os.IsNotExist(err) {
				t.Fatal("false COMPLETE")
			}
			execute(t, Options{Run: path}, false)
			execute(t, Options{Run: previous}, true)
			if fault == "full" {
				if err := os.Remove(filler); err != nil {
					t.Fatal(err)
				}
			}
			resume := opt
			resume.Run = path
			resume.Resolve = func(ctx context.Context, e *plan.Entry, a plan.Account) (gitstore.Source, error) {
				if e.ID == 1 {
					return gitstore.Source{}, errors.New("retried saved repository")
				}
				return opt.Resolve(ctx, e, a)
			}
			execute(t, resume, true)
			execute(t, Options{Run: path}, true)
			execute(t, Options{Run: previous}, true)
			if !same(filepath.Join(previous, "COMPLETE"), marker) {
				t.Fatal("previous marker changed")
			}
			for run, head := range map[string]string{previous: original, path: git(t, src, "rev-parse", "HEAD")} {
				for _, id := range []string{"1", "2"} {
					target := filepath.Join(t.TempDir(), "restored")
					git(t, src, "clone", "--mirror", filepath.Join(run, "repos", id, "git.bundle"), target)
					if git(t, target, "rev-parse", "HEAD") != head {
						t.Fatal("restored HEAD mismatch")
					}
				}
			}
		}) {
			return
		}
	}
}
