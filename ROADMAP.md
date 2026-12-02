# Roadmap

Planned and considered work for `go-selfupdater`. Priorities may change based on
issues and real-world usage.

## Near term

- [ ] Publish the first tagged release (`v0.1.0`) and validate against a real
      GoReleaser-produced release.
- [ ] Add a `Status` field for download progress (percentage) so UIs can show a
      progress bar during `Apply`.
- [ ] Verify the swapped binary (`--version`) before scheduling the restart.

## Later

- [ ] Optional Docker OTA layer (pull image + recreate container) behind an
      explicit opt-in flag; kept separate from the core binary updater because
      it needs Docker socket access.
- [ ] Pluggable release sources beyond GitHub (GitLab, Gitea, generic HTTP
      index) via the underlying `go-selfupdate` source interface.
- [ ] Retain and allow a manual rollback to the previous binary
      (`*.old.<ts>`), in addition to the automatic rollback on apply failure.
- [ ] Configurable asset filename template instead of just a prefix.
- [ ] Metrics/tracing hooks.

## Non-goals

- Business logic of the host application (DB migrations, users, templates).
- Package manager integration (apt/rpm) — use the OS package manager instead.
