# Forgekeep

Inventory multiple GitHub accounts and save verified, local Git mirrors. Written in Go with the standard library. MIT licensed. Early preview.

See the [release roadmap](ROADMAP.md) and [verification history](docs/STATUS.md).

## Quick start

Requires Go 1.24+ and Git. Run in a trusted environment. Keep all inventories and snapshots outside the source tree on a private, encrypted disk.

```sh
go build -o forgekeep ./cmd/forgekeep
umask 077
./forgekeep inventory public octocat > ../public.json
./forgekeep snapshot ../public.json ../first-snapshot octocat/Hello-World
# Read the actual path from the journal, then replace REPLACE_ID.
cat ../first-snapshot/git.jsonl
git clone --no-local ../first-snapshot/REPLACE_ID.git ../restored
```

Look up the numeric directory name in `git.jsonl` before restoring. Use an empty target. Restore only trusted repositories into a working tree. For a bare copy use `git clone --mirror --no-local`.

## Account access

`forgekeep inventory auth alice bob` reads FORGEKEEP_TOKEN_ALICE and FORGEKEEP_TOKEN_BOB from the environment. Uppercase the login and replace hyphens with underscores. Supply credentials from a secret manager in the inventory process only. The tool checks each identity with GET /user. Request only read access to selected repositories and organization memberships. Organization approval, SSO and token scope may limit visibility. Public mode discovers only public memberships. Outside collaborations are excluded from the personal query.

Inventory writes schema 1 JSON to stdout. Exit 0 means the requests succeeded within the visible scope. Exit 2 indicates partial results. Exit 1 indicates usage or output failure. Review the account errors, organizations and repository list before proceeding. Inventories contain sensitive names. A successful response may omit resources.

## Coverage and planning

Copy [examples/profiles.json](examples/profiles.json) outside the checkout and replace the fictional profiles before use. Protect reports and configuration like inventories. Both commands query GitHub metadata without cloning repositories or fetching attachments.

```sh
./forgekeep doctor --config ../profiles.json
./forgekeep plan --config ../profiles.json --out ../plan.json
```

Both print a JSON summary. Only `plan` writes the full repository list, to a new file. Exit 2 means partial results, including unmatched includes or conflicting names for one ID. Review errors and refresh before relying on coverage. Exit 1 indicates configuration, usage or output failure. A plan is separate from the schema 1 inventory required by `snapshot`.

Each auth profile selects exactly one credential source, either `token_env` or `"gh": true` for the named GitHub CLI user. Never put tokens in JSON. Set `outside_collaborators` to true only to include outside collaborations in the authenticated user query. The `organizations` list adds explicit queries even without visible membership. Filters use case-insensitive Go path patterns on owner/name. Empty includes allow all. Exclusions win within each profile. Another profile may still select the same repository.

See [plan fields and limitations](docs/PLAN.md).

## Versioned backup (M2)

Use a trusted, complete version 1 plan. Review the selected repositories first. Each run processes the entire plan. Keep the vault private, on a local disk outside this checkout. Install Git LFS when archiving repositories with LFS pointers.

```sh
./forgekeep backup --plan ../plan.json --vault ../vault
# Substitute the printed run directory for RUN.
./forgekeep resume RUN
./forgekeep verify RUN
```

Backup uses two workers by default (`--workers 1` through `16`). The first Git source in the plan supplies the profile. Authenticated requests recheck the account and repository ID. Git receives the selected credential through an isolated helper. Supply the same environment variable or named gh login as for planning. No account switch is required.

Only runs with `COMPLETE` that pass offline verification should be used for recovery. A failed operation exits 2. Read `journal.jsonl` and resume after addressing the cause. An enabled but inaccessible or uninitialized wiki can block completion. Gitlinks are recorded at HEAD. Include authorized submodule repositories in the plan separately. No URLs from .gitmodules are followed. See [vault layout and limitations](docs/VAULT.md).

## Repository data (M3)

Add `--metadata` to capture GitHub data alongside Git. This is opt-in because it also downloads release assets, including large binaries. Put an authenticated profile first for repositories with pull requests or discussions. The selected Git profile must also appear in the plan's API sources.

```sh
./forgekeep backup --plan ../plan.json --vault ../vault --metadata
# Use the absolute run path printed by the previous command.
./forgekeep verify RUN
./forgekeep backup --plan ../plan.json --vault ../vault --incremental RUN
```

The export includes repository details and topics, labels, milestones, issues, pull requests, comments, reviews, review threads, discussions, releases and assets. Check `metadata/summary.json` and `metadata/missing.jsonl` under each repository. Links to uploads in Markdown are reported separately. A failed asset or partial API response prevents completion. See [export format and retry behavior](docs/METADATA.md).

## Accounts and organizations (M4)

These options add exports to a versioned backup. Start with a small plan. Choose only organizations you are authorized to archive. List each one in the profile configuration before planning and again in `--orgs`. Names below are fictional.

```sh
./forgekeep backup --plan ../plan.json --vault ../vault --accounts --orgs sample-team
./forgekeep backup --plan ../plan.json --vault ../vault --runs 10 --logs 2 \
  --artifacts 3 --pages 1 --packages 2 --images 1 --max-bytes 268435456
```

The second command starts a separate backup with optional downloads for personal repositories and accounts. Add `--orgs` to include authorized organizations. Add `--metadata` to either command for M3 data. All additional exports are disabled by default.

Read `coverage.json` even if the run has a `COMPLETE` marker. Optional resources may be denied, expired, filtered or limited. Store the archive on a private disk. Logs, images and other user-generated files can contain sensitive data. See [coverage, supported registries and limits](docs/ACCOUNTS.md).

## Offline recovery and comparison (M5)

Use a verified versioned run and a new destination outside the vault. Replace the example paths and repository name with your own. The original mirror cache and GitHub credentials are unnecessary.

```sh
./forgekeep restore /archive/vault/runs/RUN --repo sample-alfa/project --to "./Recovered project"
./forgekeep compare /archive/vault/runs/OLD /archive/vault/runs/NEW
```

Open `repository/` for the working copy, `wiki/` for the saved wiki and `index.html` for the repository metadata. Restore rejects existing destinations and symlinks in the selected tree. Automatic pruning is disabled. See [recovery details](docs/RESTORE.md), [permissions](docs/PERMISSIONS.md) and [scheduling and builds](docs/OPERATIONS.md).

## Git snapshots (legacy inventory workflow)

`forgekeep snapshot INVENTORY NEW_DIR [OWNER/REPO]` operates on a trusted inventory. **Omitting OWNER/REPO selects the entire file**, including forks, archived and private repositories. Start small. Check free disk space. Each run downloads a fresh copy. The parent directory must exist. The target must be new.

Git uses its own HTTPS credential helper. Snapshot removes FORGEKEEP_TOKEN_*, GH_TOKEN and GITHUB_TOKEN from the Git environment. Remove other API credentials before running it. Duplicate IDs or case-insensitive repository names are rejected. Use a helper authorized for the chosen repository. No push is required. Git may record the source URL in the bare clone. Source names can change after inventory. Refresh before copying. The preview does not recheck repository IDs or detect existing credential limitations.

Each successful mirror passes `git fsck --full`. The output contains `<id>.git/`, a per-repository `git.jsonl` journal and a final `GIT_COMPLETE` count only after all selected mirrors pass. A failed batch returns 2. Keep any successful mirrors. Inspect the journal and retry failed repositories into fresh directories.

**Scope of snapshot** — Git objects and advertised refs only. LFS pointers are copied, LFS payloads are not. No wiki, submodule recursion, issues, releases, organization settings, incremental storage or automatic retries yet. A clean fsck cannot prove all remote data was visible. See [the implementation brief](CODEX_TASK.md) and [design](docs/ARCHITECTURE.md).

## Development

Run `gofmt -w cmd internal`, `go vet ./...`, `go test -count=1 ./...` and `go test -race -count=1 ./...`. Tests use synthetic responses and local repositories. Never include a real inventory in a contribution. The [MIT license](LICENSE) covers Forgekeep. Rights to archived material remain with its owners.
