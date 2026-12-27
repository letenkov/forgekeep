#!/bin/sh
# Configure absolute paths and credentials in the trusted scheduler environment.
set -eu
umask 077
export PATH="/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
bin=/usr/local/bin/forgekeep
root="$HOME/Forgekeep"
plan="$root/plan-$(date -u +%Y%m%dT%H%M%SZ)-$$.json"
"$bin" plan --config "$root/profiles.json" --out "$plan"
run=$("$bin" backup --plan "$plan" --vault "$root/vault")
"$bin" verify "$run"
