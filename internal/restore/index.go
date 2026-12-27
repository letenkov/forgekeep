package restore

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/letenkov/forgekeep/internal/gitstore"
	"github.com/letenkov/forgekeep/internal/plan"
)

const header = `<!doctype html><html lang="en"><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Forgekeep archive</title>
<style>body{font:16px/1.5 system-ui;max-width:64rem;margin:3rem auto;padding:0 1rem;color:#173040}
summary{cursor:pointer;padding:.65rem 0;font-weight:600} details{border-top:1px solid #ccd6dc}
nav{display:flex;flex-wrap:wrap;gap:.45rem 1rem;margin:2rem 0} a{color:#175b85}
pre,p{white-space:pre-wrap;overflow-wrap:anywhere}pre{background:#f3f6f7;padding:1rem}
h2{margin-top:2rem}small{font-size:.85rem;color:#436077}</style><body>`

func (a archive) index(ctx context.Context, dst string, e *plan.Entry) error {
	return gitstore.Atomic(filepath.Join(dst, "index.html"), func(out io.Writer) error {
		w := bufio.NewWriter(out)
		fmt.Fprintf(w, "%s<h1>%s</h1><p>Repository ID %d</p>", header, html.EscapeString(e.Name), e.ID)
		if a.plan.Metadata {
			dir := filepath.Join(a.dir(e.ID), "metadata")
			var receipt struct{ Files map[string]string }
			b, err := os.ReadFile(filepath.Join(a.dir(e.ID), "repo.json"))
			if err != nil {
				return err
			}
			if err = json.Unmarshal(b, &receipt); err != nil {
				return err
			}
			names := []string{}
			for file := range receipt.Files {
				if strings.HasPrefix(file, "metadata/") && filepath.Ext(file) == ".jsonl" {
					name := filepath.Base(file)
					info, err := os.Lstat(filepath.Join(dir, name))
					if err != nil || !info.Mode().IsRegular() {
						return fmt.Errorf("unsafe metadata file")
					}
					if info.Size() > 0 {
						names = append(names, name)
					}
				}
			}
			slices.Sort(names)
			fmt.Fprint(w, "<nav>")
			for i, file := range names {
				fmt.Fprintf(w, `<a href="#section-%d">%s</a>`, i, html.EscapeString(strings.TrimSuffix(file, ".jsonl")))
			}
			fmt.Fprint(w, "</nav>")
			for i, file := range names {
				fmt.Fprintf(w, `<h2 id="section-%d">%s</h2>`, i, html.EscapeString(strings.TrimSuffix(file, ".jsonl")))
				if err := render(ctx, w, filepath.Join(dir, file), ""); err != nil {
					return err
				}
			}
		}
		if a.plan.Extras != nil {
			fmt.Fprint(w, "<h2>Repository access and additional records</h2>")
			if err := render(ctx, w, filepath.Join(a.path, "records.jsonl"), "repo/"+e.Name); err != nil {
				return err
			}
		}
		if !a.plan.Metadata && a.plan.Extras == nil {
			fmt.Fprint(w, "<p>No metadata requested.</p>")
		}
		fmt.Fprint(w, "</body></html>")
		return w.Flush()
	})
}

func render(ctx context.Context, w io.Writer, path, scope string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var row map[string]any
		if err = d.Decode(&row); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if scope != "" && row["scope"] != scope {
			continue
		}
		title := "Record"
		for _, key := range []string{"title", "name", "kind", "full_name", "body", "id"} {
			if v := row[key]; v != nil {
				title = fmt.Sprint(v)
				break
			}
		}
		b, err := json.MarshalIndent(row, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "<details><summary>%s</summary>", html.EscapeString(fmt.Sprintf("%.160s", title)))
		for _, k := range []string{"state", "created_at", "createdAt", "url", "html_url"} {
			if v, ok := row[k].(string); ok {
				fmt.Fprintf(w, "<small>%s</small><br>", html.EscapeString(v))
			}
		}
		for _, k := range []string{"body", "description"} {
			if v, ok := row[k].(string); ok {
				fmt.Fprintf(w, "<p>%s</p>", html.EscapeString(v))
			}
		}
		fmt.Fprintf(w, "<details><summary>JSON</summary><pre>%s</pre></details></details>", html.EscapeString(string(b)))
	}
}
