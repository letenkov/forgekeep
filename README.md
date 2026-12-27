# Forgekeep

[![CI](https://github.com/letenkov/forgekeep/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/letenkov/forgekeep/actions/workflows/ci.yml)
[![Go 1.24+](https://img.shields.io/badge/Go-1.24%2B-007d9c)](go.mod)
[![License MIT](https://img.shields.io/badge/license-MIT-327a45)](LICENSE)

Forgekeep is a command-line tool for backing up GitHub.com repositories from multiple accounts to a local disk. Review the selection before downloading, keep independent snapshots and restore a working copy without GitHub access.

**First release · [v0.1.0](https://github.com/letenkov/forgekeep/releases/tag/v0.1.0)**. Test a restore before relying on a backup. See the [changelog](CHANGELOG.md), [roadmap](ROADMAP.md) and [verification history](docs/STATUS.md).

## Install a release

Download the binary for your OS and CPU and `SHA256SUMS` from the same release. Use `darwin` for macOS, `arm64` for Apple silicon and `amd64` for Intel or AMD x86-64. Install system Git and, for backups with LFS pointers, Git LFS.

Compare the SHA-256 hash with the entry for that filename before running it. For example, on Apple silicon run `shasum -a 256 forgekeep-darwin-arm64`. On Linux use `sha256sum` and on Windows use `Get-FileHash -Algorithm SHA256`. The binaries are unsigned. Checksums detect corruption but do not authenticate the publisher.

Rename the verified file to `forgekeep` or `forgekeep.exe` on Windows. On macOS and Linux run `chmod +x forgekeep`.

## What you can recover

| Data | Result |
| --- | --- |
| Git, wiki and Git LFS | A local working copy with saved refs, HEAD and available LFS content. Wiki history restores separately. |
| Issues, pull requests, discussions and releases | Optional JSONL exports, a local HTML index and downloaded release assets. GitHub objects are not recreated. |
| Accounts, organizations, Actions, Pages and packages | Optional records and selected downloads. Check `coverage.json` for denied, expired or limited resources. |

## Build from source

Use Go 1.24 or newer and system Git. Install Git LFS on the backup machine for repositories with LFS pointers. GitHub CLI is optional. From the repository root, run the command for your platform.

**macOS or Linux**

```sh
go build -o forgekeep ./cmd/forgekeep
```

**Windows PowerShell**

```powershell
go build -o forgekeep.exe ./cmd/forgekeep
```

The examples below use a POSIX shell. On Windows, use Git Bash or adapt paths for PowerShell. For an offline rehearsal with synthetic data, run `go test -count=1 -run '^TestSelectedRepositoryRecovery$' ./cmd/forgekeep`.

## Back up one repository

### 1. Choose a private workspace

Use a fresh directory outside the checkout on a trusted, encrypted disk. Keep the same shell open for the following steps. Stop if any command fails.

```sh
umask 077
WORK="$HOME/Forgekeep"
mkdir "$WORK" && cp examples/one-repo.json "$WORK/profiles.json"
```

Edit the copied [single-repository profile](examples/one-repo.json). Replace `sample-alfa` with your GitHub login and `sample-alfa/selected` with the exact repository name. Set `token_env` to the **name** of an environment variable supplied by your secret manager. Keep its value out of JSON, shell history and logs. Alternatively, replace the `token_env` field with `"gh": true` to use the named GitHub CLI login.

Grant only the required [read permissions](docs/PERMISSIONS.md). Discovery lists visible repositories and organizations before applying filters. Plans and summaries can contain other project names.

### 2. Inspect the selection

```sh
./forgekeep doctor --config "$WORK/profiles.json"
./forgekeep plan --config "$WORK/profiles.json" --out "$WORK/plan.json"
```

Both commands query metadata. Only `plan` writes the complete list, and it requires a new output file. Inspect `$WORK/plan.json` locally. For this example, confirm `partial` is false, `unique` is 1 and the sole `repositories` entry has the expected ID, full name and sources. Exit 2 indicates a partial result. Resolve errors and generate a new plan before continuing.

### 3. Create and verify a run

```sh
./forgekeep backup --plan "$WORK/plan.json" --vault "$WORK/vault"
```

Copy the absolute run path printed by the command into `RUN` below. A path alone does not mean the operation succeeded. Check the exit status and the `COMPLETE` marker.

```sh
RUN="/absolute/path/to/vault/runs/REPLACE_RUN"
test -f "$RUN/COMPLETE" && ./forgekeep verify "$RUN"
```

If backup exits 2 after creating a run, inspect `journal.jsonl`. Once the cause is resolved, run `./forgekeep resume "$RUN"` with the same credentials, then verify again. If the plan or its checksum was never saved, start a new backup. Keep the last verified snapshot until you have tested its replacement.

### 4. Restore without credentials

Substitute the repository name from the saved plan. Choose a **new** destination outside the vault. To recover on another machine, transfer `format.json`, the chosen directory under `runs/` and the entire `objects/` directory, preserving the layout. No mirror cache, token or GitHub CLI is required.

```sh
./forgekeep restore "$RUN" --repo sample-alfa/selected --to "$WORK/Recovered project"
git -C "$WORK/Recovered project/repository" fsck --full
git -C "$WORK/Recovered project/repository" show-ref
```

Compare HEAD, refs and file hashes with a trusted reference. Empty repositories have no refs. Open `repository/` for the working copy, `wiki/` for a saved wiki and `index.html` for the local index. Set `OLD_RUN` to a previous verified run path and use `./forgekeep compare "$OLD_RUN" "$RUN"` to inspect changes.

## Additional backup options

Each backup below includes Git for **all** repositories in the plan. To save repository data and release assets, run the following command.

```sh
./forgekeep backup --plan "$WORK/plan.json" --vault "$WORK/vault" --metadata
```

For the next run, set `METADATA_RUN` to the absolute path printed above. Keep both runs in the same vault.

```sh
METADATA_RUN="/absolute/path/to/vault/runs/REPLACE_METADATA_RUN"
./forgekeep verify "$METADATA_RUN" &&
  ./forgekeep backup --plan "$WORK/plan.json" --vault "$WORK/vault" --incremental "$METADATA_RUN"
```

The following example starts a separate run with optional downloads. Check permissions and storage limits before enabling these flags.

```sh
./forgekeep backup --plan "$WORK/plan.json" --vault "$WORK/vault" --runs 10 --logs 2 \
  --artifacts 3 --pages 1 --packages 2 --images 1 --max-bytes 268435456
```

- **Profiles.** The [multi-account example](examples/profiles.json) shows public and authenticated access. Empty includes allow all. Exclusions win within a profile. Another profile may select the same repository. Use `outside_collaborators` only when intended. Review [plan fields and limits](docs/PLAN.md).
- **Git.** The first Git source supplies the profile. Authenticated requests recheck identity and repository ID. The default is two workers, adjustable with `--workers` from 1 to 16. An inaccessible or uninitialized wiki can block completion. Plan submodule repositories separately.
- **Metadata.** Use an authenticated Git profile also listed in API sources for reviews and discussions. Inspect `metadata/summary.json` and `metadata/missing.jsonl` in each repository. Incremental collection applies to issues and comments. See [metadata behavior](docs/METADATA.md).
- **Account data.** Add `--accounts` for profile exports. For authorized organizations, list names in the profile's `organizations` before planning and in `--orgs` during backup. Account exports can reference projects outside the plan. The download budget excludes Git, LFS, API JSON and release assets. Review [coverage and registry limits](docs/ACCOUNTS.md).

## Recovery limits and operations

A verified run proves consistency with its stored checksums. It cannot prove who created the archive or that GitHub exposed every resource. Check optional export warnings even when `COMPLETE` exists. Restore rejects existing destinations and symlinks in the selected tree. There is no automatic pruning. Objects can be shared across runs.

See [vault layout](docs/VAULT.md), [offline recovery](docs/RESTORE.md), [scheduling and builds](docs/OPERATIONS.md) and [architecture](docs/ARCHITECTURE.md). Detailed guides are in Russian.

## Legacy inventory and mirrors

The schema 1 workflow remains available for standalone Git mirrors. It uses a different input format from `plan`. Replace the fictional names and review the inventory before copying.

```sh
./forgekeep inventory public sample-alfa > "$WORK/public.json"
./forgekeep snapshot "$WORK/public.json" "$WORK/first-snapshot" sample-alfa/selected
```

`inventory auth alice bob` reads `FORGEKEEP_TOKEN_ALICE` and `FORGEKEEP_TOKEN_BOB`. Uppercase logins and replace hyphens with underscores. Exit 1 indicates an inventory usage or output error, and 2 means partial results.

**Omitting the repository name selects the entire inventory.** Snapshot uses the system Git HTTPS helper. It removes `FORGEKEEP_TOKEN_*`, `GH_TOKEN` and `GITHUB_TOKEN` from Git's environment. Remove other credentials yourself. Refresh the inventory before copying because this workflow does not recheck repository IDs.

Each mirror passes `git fsck --full`. Check `git.jsonl` for numeric paths and `GIT_COMPLETE` for batch success. Retry failures in a fresh directory. Recover a trusted mirror with `git clone --no-local PATH_TO_ID.git NEW_DIR`. Mirrors contain Git objects and LFS pointers only. They omit LFS payloads, wiki and API exports.

## Development

```sh
gofmt -l cmd internal
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

Use synthetic data and temporary directories. Never commit inventories, credentials or mirrors. The [MIT license](LICENSE) covers Forgekeep. Rights to archived material remain with its owners.
