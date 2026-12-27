package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/letenkov/forgekeep/internal/export"
	"github.com/letenkov/forgekeep/internal/gitstore"
)

func (v *run) collect(ctx context.Context) error {
	c := export.Collector{Plan: v.plan, HTTP: v.HTTP, Access: accountClient, Objects: v.objects()}
	var report export.Report
	err := gitstore.Atomic(filepath.Join(v.path, "records.jsonl"), func(w io.Writer) error {
		var err error
		report, err = c.Capture(ctx, w)
		return err
	})
	if err != nil {
		return err
	}
	if err = gitstore.WriteJSON(filepath.Join(v.path, "coverage.json"), report); err != nil {
		return err
	}
	if report.Warnings > 0 && v.Warnings != nil {
		fmt.Fprintf(v.Warnings, "Export warnings: %d (see coverage.json)\n", report.Warnings)
	}
	if report.Failed {
		return errors.New("incomplete export, see coverage.json")
	}
	return ctx.Err()
}

func (v *run) checkExtras() (map[string]string, error) {
	var report export.Report
	if read(filepath.Join(v.path, "coverage.json"), &report) != nil || report.Failed || report.Finished.IsZero() ||
		!dirOK(filepath.Join(v.root, "objects")) || !dirOK(v.objects()) {
		return nil, errors.New("invalid coverage report")
	}
	hashes := map[string]string{}
	for _, file := range []string{"records.jsonl", "coverage.json"} {
		hash, _, err := gitstore.Digest(filepath.Join(v.path, file))
		if err != nil {
			return nil, err
		}
		hashes[file] = hash
	}
	if err := gitstore.ValidateLFS(v.objects(), report.Objects); err != nil {
		return nil, errors.New("invalid extra object")
	}
	return hashes, nil
}
