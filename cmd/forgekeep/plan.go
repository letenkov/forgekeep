package main

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/letenkov/forgekeep/internal/discovery"
	"github.com/letenkov/forgekeep/internal/plan"
)

func planning(ctx context.Context, args []string, h *http.Client, w io.Writer) int {
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	config := flags.String("config", "", "profile configuration")
	out := flags.String("out", "", "new plan file")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *config == "" || (args[0] == "plan") != (*out != "") {
		return 1
	}
	f, err := os.Open(*config)
	if err != nil {
		return 1
	}
	cfg, err := discovery.Read(f)
	f.Close()
	if err != nil {
		return 1
	}
	dir := "."
	if *out != "" {
		if _, err := os.Lstat(*out); !os.IsNotExist(err) {
			return 1
		}
		dir = filepath.Dir(*out)
	}
	result := plan.Build(ctx, h, cfg)
	result.Free = plan.Free(dir)
	if *out != "" {
		file, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return 1
		}
		err = json.NewEncoder(file).Encode(result)
		if closeErr := file.Close(); err != nil || closeErr != nil {
			return 1
		}
	}
	result.Repos = nil
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if enc.Encode(result) != nil {
		return 1
	}
	if result.Partial {
		return 2
	}
	return 0
}
