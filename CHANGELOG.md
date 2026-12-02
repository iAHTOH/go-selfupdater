# Changelog

All notable changes to this project are documented here. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and this project
adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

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
