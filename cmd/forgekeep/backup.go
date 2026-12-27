package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"

	"github.com/letenkov/forgekeep/internal/vault"
)

func archive(ctx context.Context, args []string, h *http.Client, w io.Writer) int {
	opt := vault.Options{HTTP: h, Output: w, Resolve: vault.GitHub(h)}
	if args[0] == "backup" {
		flags := flag.NewFlagSet("backup", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.StringVar(&opt.Plan, "plan", "", "plan file")
		flags.StringVar(&opt.Vault, "vault", "", "vault directory")
		flags.BoolVar(&opt.Metadata, "metadata", false, "include repository data and release assets")
		flags.StringVar(&opt.Previous, "incremental", "", "verified prior metadata run")
		flags.IntVar(&opt.Workers, "workers", 2, "workers")
		if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || opt.Plan == "" || opt.Vault == "" || opt.Workers < 1 || opt.Workers > 16 {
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
