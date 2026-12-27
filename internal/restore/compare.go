package restore

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/letenkov/forgekeep/internal/export"

	"github.com/letenkov/forgekeep/internal/gitstore"
)

type change struct {
	ID     int64    `json:"id"`
	Before string   `json:"before,omitempty"`
	After  string   `json:"after,omitempty"`
	Status string   `json:"status"`
	Files  []string `json:"files,omitempty"`
}

type item struct {
	name  string
	Files map[string]string
}

func (a archive) items() (map[int64]item, error) {
	items := map[int64]item{}
	for _, e := range a.plan.Repos {
		b, err := os.ReadFile(filepath.Join(a.dir(e.ID), "repo.json"))
		if err != nil {
			return nil, err
		}
		r := item{name: e.Name}
		if err = json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		// Timestamps in the export summary change on every collection.
		delete(r.Files, "metadata/summary.json")
		items[e.ID] = r
	}
	return items, nil
}

func (a archive) coverage() (export.Report, error) {
	var report export.Report
	data, err := os.ReadFile(filepath.Join(a.path, "coverage.json"))
	if err != nil {
		return report, err
	}
	err = json.Unmarshal(data, &report)
	report.Started, report.Finished = time.Time{}, time.Time{}
	return report, err
}

func Compare(ctx context.Context, left, right string, out io.Writer) error {
	a, err := open(ctx, left)
	if err != nil {
		return err
	}
	b, err := open(ctx, right)
	if err != nil {
		return err
	}
	old, err := a.items()
	if err != nil {
		return err
	}
	current, err := b.items()
	if err != nil {
		return err
	}
	ids := maps.Clone(old)
	maps.Copy(ids, current)
	result := struct {
		Changes   []change `json:"changes"`
		Unchanged int      `json:"unchanged"`
		Coverage  bool     `json:"coverage_changed"`
		Extras    bool     `json:"extra_records_changed"`
	}{Changes: []change{}}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		x, y := old[id], current[id]
		c := change{ID: id, Before: x.name, After: y.name}
		switch {
		case x.name == "":
			c.Status = "added"
		case y.name == "":
			c.Status = "removed"
		default:
			for file, hash := range x.Files {
				if y.Files[file] != hash {
					c.Files = append(c.Files, file)
				}
			}
			for file := range y.Files {
				if _, ok := x.Files[file]; !ok {
					c.Files = append(c.Files, file)
				}
			}
			slices.Sort(c.Files)
			switch {
			case x.name != y.name:
				c.Status = "renamed"
			case len(c.Files) > 0:
				c.Status = "changed"
			default:
				result.Unchanged++
				continue
			}
		}
		result.Changes = append(result.Changes, c)
	}
	result.Extras = (a.plan.Extras == nil) != (b.plan.Extras == nil)
	result.Coverage = result.Extras
	if a.plan.Extras != nil && b.plan.Extras != nil {
		leftReport, err := a.coverage()
		if err != nil {
			return err
		}
		rightReport, err := b.coverage()
		if err != nil {
			return err
		}
		result.Coverage = !reflect.DeepEqual(leftReport, rightReport)
		x, _, err := gitstore.Digest(filepath.Join(a.path, "records.jsonl"))
		if err != nil {
			return err
		}
		y, _, err := gitstore.Digest(filepath.Join(b.path, "records.jsonl"))
		if err != nil {
			return err
		}
		result.Extras = x != y
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}
