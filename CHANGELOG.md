# Changelog

## Unreleased

The first release is planned as `v0.1.0`. No release date has been set.

### Added

- Discover repositories across GitHub.com accounts and organizations. Review coverage with `doctor` and save a version 1 plan with `plan`.
- Create versioned backups with Git bundles, wiki history and shared Git LFS objects. Resume incomplete runs and verify snapshots offline.
- Export repository metadata, discussions, reviews and release assets on request. Optional account, organization, Actions, Pages and package exports report coverage gaps.
- Restore a repository into a new directory without GitHub access. Compare verified runs by repository ID, exported records and coverage.
- Build for Linux, macOS and Windows on amd64 and arm64. CI tests all three operating systems before packaging binaries and SHA-256 checksums.

### Reliability and privacy

- Preserve API filters across pages and validate numeric organization links against known membership IDs.
- Reject ambiguous repository selections, changed plans and inconsistent exports before marking a run complete.
- Limit credential forwarding, isolate API cookies and mask the active API token in repository metadata strings.
- Check recovery from interruption and storage exhaustion with [offline stress tests](docs/OPERATIONS.md).

### Compatibility and limits

- The original `inventory` and `snapshot` commands still use schema 1. Their mirrors are separate from versioned backups.
- GitHub metadata is a readable export. Restore does not recreate issues or settings on GitHub.
- [Recovery restrictions](docs/RESTORE.md) and [optional export limits](docs/ACCOUNTS.md) apply. Keep all backup data private and retain shared objects when moving a run.
