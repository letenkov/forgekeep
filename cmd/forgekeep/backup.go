package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/letenkov/forgekeep/internal/restore"
	"github.com/letenkov/forgekeep/internal/vault"
)

func archive(ctx context.Context, args []string, h *http.Client, w io.Writer) int {
	if args[0] == "restore" || args[0] == "compare" {
		return offline(ctx, args, w)
	}
	opt := vault.Options{HTTP: h, Output: w, Warnings: os.Stderr, Resolve: vault.GitHub(h)}
	if args[0] == "backup" {
		flags := flag.NewFlagSet("backup", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.StringVar(&opt.Plan, "plan", "", "plan file")
		flags.StringVar(&opt.Vault, "vault", "", "vault directory")
		flags.BoolVar(&opt.Metadata, "metadata", false, "include repository data and release assets")
		flags.StringVar(&opt.Previous, "incremental", "", "verified prior metadata run")
		extra := &opt.Extras
		flags.BoolVar(&extra.Accounts, "accounts", false, "profiles, gists, projects and access")
		flags.StringVar(&extra.Orgs, "orgs", "", "comma-separated permitted organizations")
		flags.IntVar(&extra.Runs, "runs", 0, "workflow runs per repository")
		flags.IntVar(&extra.Logs, "logs", 0, "log archives per repository")
		flags.IntVar(&extra.Artifacts, "artifacts", 0, "artifacts per repository")
		flags.IntVar(&extra.Packages, "packages", 0, "packages per owner and type")
		flags.IntVar(&extra.Images, "images", 0, "GHCR versions per owner")
		flags.IntVar(&extra.Pages, "pages", 0, "Pages build artifacts per repository")
		flags.Int64Var(&extra.Bytes, "max-bytes", 256<<20, "total extra download bytes")
		flags.IntVar(&opt.Workers, "workers", 2, "workers")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || opt.Plan == "" || opt.Vault == "" {
			return 1
		}
		if opt.Workers < 1 || opt.Workers > 16 || extra.Bytes <= 0 || extra.Bytes > 1<<40 {
			return 1
		}
	} else {
		if len(args) != 2 || args[1] == "" {
			return 1
		}
		opt.Run = args[1]
		if args[0] == "verify" {
			opt.Resolve = nil
		}
	}
	if err := vault.Execute(ctx, opt); err != nil {
		fmt.Fprintln(w, err)
		return 2
	}
	return 0
}

func offline(ctx context.Context, args []string, w io.Writer) int {
	var err error
	if args[0] == "compare" {
		if len(args) != 3 {
			return 1
		}
		err = restore.Compare(ctx, args[1], args[2], w)
	} else {
		if len(args) < 3 {
			return 1
		}
		flags := flag.NewFlagSet("restore", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		name := flags.String("repo", "", "repository name")
		to := flags.String("to", "", "new destination")
		if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *name == "" || *to == "" {
			return 1
		}
		err = restore.Run(ctx, args[1], *name, *to)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}
