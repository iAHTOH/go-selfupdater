# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project
adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- `Status.Changelog`: release body prepared for display, plus exported
  helpers `Changelog(body string) string` (defaults) and
  `FormatChangelog(body string, ChangelogOptions) string` (configurable).
  By default the GoReleaser footer, markdown headings, commit hashes, merge
  commits and release/chore noise are stripped.
- `Config.Changelog` / `ChangelogOptions` with `KeepFooter`, `KeepHeadings`,
  `KeepHashes`, `KeepMergeCommits`, `KeepNoise`: anyone using the library
  chooses how clean the changelog is (zero value = clean).
- `Status.RecentReleases` with `ReleaseInfo` entries: the newest releases are
  cached on every successful check, so a UI can show changelogs of several
  versions without extra GitHub API calls (`StatusReleaseLimit` caps the list
  at 8; drafts and, unless allowed, pre-releases are skipped).
- `ErrUpdateInProgress`: `Apply` and `CheckNow` reject concurrent calls;
  `ApplyHandler`/`CheckHandler` respond with `409 Conflict`.
- `httpSource`: release asset downloads go through `Config.HTTPClient`
  (proxy/timeouts apply to binary and `checksums.txt` downloads).
- Detect the executable's parent-directory writability (`ETXTBSY`-safe
  replacement requires a writable directory; both file and dir are checked).
- Symlinks are resolved with `filepath.EvalSymlinks` before writability checks.

### Changed

- `go-selfupdate` pinned to v1.7.x; module requires Go 1.26 (upstream-driven).

### Fixed

- `applying` flag is now an `atomic.Bool` and is released on apply errors so
  a failed apply no longer blocks future attempts.

### Added

- Initial extraction of a portable self-update library.
- GitHub Releases detection with SemVer and optional pre-releases.
- Environment detection (container, writable executable) and `CanSelfUpdate`.
- Binary download with SHA-256 verification via `checksums.txt`.
- Asynchronous restart: binary is swapped, then the process is replaced after
  a short delay so HTTP handlers can respond first.
- `net/http` handlers: `StatusHandler`, `CheckHandler`, `ApplyHandler`.
- Background checker with configurable interval.
- Hooks: `OnUpdateAvailable`, `BeforeRestart`.
- GoReleaser configuration example in the README.
