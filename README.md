# go-selfupdater

A small, framework-agnostic self-update library for self-hosted Go
applications. It checks GitHub Releases for a newer version, exposes status
over HTTP, and — when running on a host with a writable executable — downloads,
verifies (SHA-256) and swaps the running binary, then restarts the process.

It works both on bare metal (systemd) and inside containers. Inside a container
the binary cannot be replaced in place, so the library only reports that an
update is available and the application is expected to respond with a manual
update procedure (for example `docker compose pull && docker compose up -d`).

The library knows nothing about your application. Everything is wired through
`Config` and the optional `Hooks`.

## Features

- GitHub Releases based, SemVer aware, optional pre-releases.
- Checksum verification via `checksums.txt` (SHA-256).
- Environment detection: inside a container or not; writable executable or not.
- Drop-in `net/http` handlers: status, force-check, apply.
- Background checker on a configurable interval.
- Restart via `exec(2)` on Unix (same PID, transparent to systemd) with a
  Windows fallback.
- Connection-friendly: `Apply` swaps the binary and schedules the restart
  asynchronously, so an HTTP handler can still write its response first.
- Tidy changelogs (`Status.Changelog`, `Status.RecentReleases`): the
  GoReleaser footer, markdown headings, commit hashes, merge commits and
  release/chore noise are stripped — every step is configurable through
  `Config.Changelog`.

## Changelog in the status

`Status.Changelog` is the latest release body prepared for display, and
`Status.RecentReleases` keeps the newest releases (up to
`StatusReleaseLimit`, filled by the same request that detects the latest
version — no extra API calls). Both go through `FormatChangelog`, whose
output is clean by default:

```go
// Default: only what a reader needs.
st.Changelog // "* feat(ui): tidy changelog"

// Keep any of the parts back, e.g. commit hashes and headings:
upd, _ := selfupdater.New(selfupdater.Config{
	// ...
	Changelog: selfupdater.ChangelogOptions{KeepHashes: true, KeepHeadings: true},
})
```

Options: `KeepFooter`, `KeepHeadings`, `KeepHashes`, `KeepMergeCommits`,
`KeepNoise`. The zero value is `DefaultChangelogOptions()` (all stripped).

## Requirements

- Go 1.26+ (follows `github.com/creativeprojects/go-selfupdate`).
- Releases must contain an asset for the current `GOOS`/`GOARCH` and a
  `checksums.txt` file (see the GoReleaser snippet below).

## Usage

```go
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	selfupdater "github.com/iAHTOH/go-selfupdater"
)

func main() {
	upd, err := selfupdater.New(selfupdater.Config{
		CurrentVersion: version, // set via -ldflags "-X main.version=1.2.3"
		RepoOwner:      "iAHTOH",
		RepoName:       "my-app",
		AssetPrefix:    "my-app", // assets named my-app_<ver>_<os>_<arch>.tar.gz
		// CheckInterval:   6 * time.Hour, // default
		// AllowPreRelease: false,
		// GitHubToken:     os.Getenv("GITHUB_TOKEN"), // optional: private repos / rate limits
		// HTTPClient:      &http.Client{Timeout: 30 * time.Second}, // optional: proxy, timeouts, tests
		Hooks: selfupdater.Hooks{
			OnUpdateAvailable: func(st selfupdater.Status) {
				slog.Info("update available", "latest", st.LatestVersion)
			},
			BeforeRestart: func() error {
				// Close DB connections, stop workers, flush logs.
				return nil
			},
		},
	})
	if err != nil {
		slog.Error("self-updater init", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	upd.Start(ctx) // background checks

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", upd.StatusHandler())
	mux.HandleFunc("POST /api/version/check", upd.CheckHandler())
	mux.HandleFunc("POST /api/version/apply", upd.ApplyHandler())

	srv := &http.Server{Addr: ":8080", Handler: mux}
	go func() { _ = srv.ListenAndServe() }()

	<-ctx.Done()
	_ = srv.Shutdown(context.Background())
}
```

### Endpoints

| Method | Handler         | Description                                                      | Responses |
|--------|-----------------|------------------------------------------------------------------|-----------|
| GET    | `StatusHandler` | Cached `Status` as JSON                                          | `200` |
| POST   | `CheckHandler`  | Force a check now, returns the new `Status`                      | `200`, `409` (already in progress), `502` (with `error`), `405` |
| POST   | `ApplyHandler`  | Download + verify + swap binary, schedule restart                | `202` restarting, `400` (in container / not writable), `409` no update / already in progress, `405` |

`GET /api/version` example:

```json
{
  "current_version": "1.2.2",
  "latest_version": "1.2.3",
  "update_available": true,
  "in_container": false,
  "can_self_update": true,
  "release_url": "https://github.com/iAHTOH/my-app/releases/tag/v1.2.3",
  "release_notes": "## Changes\n- ...",
  "last_checked_at": "2026-12-02T06:00:00Z"
}
```

## GoReleaser

The updater picks the asset matching `GOOS`/`GOARCH`. Provide a
`checksums.txt` asset. A minimal `.goreleaser.yaml`:

```yaml
version: 2
project_name: my-app

builds:
  - env: [CGO_ENABLED=0]
    goos: [linux, darwin, windows]
    goarch: [amd64, arm64, arm]
    goarm: [7]
    ldflags:
      - -s -w
      - -X main.version={{.Version}}

archives:
  # Names like my-app_1.2.3_linux_amd64.tar.gz so AssetPrefix="my-app" matches.
  - name_template: "{{ .ProjectName }}_{{ .Version }}_{{ .Os }}_{{ .Arch }}{{ with .Arm }}v{{ . }}{{ end }}"
    formats: [tar.gz]
    format_overrides:
      - goos: windows
        formats: [zip]

checksum:
  name_template: "checksums.txt"
  algorithm: sha256

release:
  prerelease: auto
```

## Environment detection

- **In container**: `/.dockerenv`, `/run/.containerenv`, or `IN_CONTAINER=true`.
- **Writable executable**: POSIX `access(2)` check on the resolved executable
  path (symlinks resolved via `filepath.EvalSymlinks`, so systemd symlinked
  installs work). Both the executable file **and its parent directory** must
  be writable: on Linux a running binary cannot be overwritten directly
  (`ETXTBSY`), so the updater writes a temporary file next to it and renames
  it over the original, which requires a writable directory.
- **`CanSelfUpdate`** is `true` only when **not** in a container **and** the
  executable is writable.

## Security notes

- Only assets for your own repository are downloaded; `checksums.txt` (SHA-256)
  is verified before replacing the binary.
- Run the service as a dedicated user with write access only to its own binary
  directory (e.g. `/usr/local/bin`).
- In containers, do not enable in-place updates; update by pulling a new image.

## License

MIT. See [LICENSE](LICENSE).
