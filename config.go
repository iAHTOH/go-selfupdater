// Package selfupdater provides a portable, framework-agnostic self-update
// mechanism for self-hosted Go applications. It checks GitHub Releases for a
// newer version, reports status, and (when running on a host with a writable
// executable) downloads, verifies and swaps the running binary, then restarts.
//
// The package knows nothing about the host application's business logic. All
// integration happens through Config and the Hooks interface.
package selfupdater

import (
	"log/slog"
	"net/http"
	"time"
)

// DefaultCheckInterval is used when Config.CheckInterval is zero.
const DefaultCheckInterval = 6 * time.Hour

// Hooks lets the host application observe update events and react before a
// restart. All fields are optional; nil hooks are ignored.
type Hooks struct {
	// OnUpdateAvailable is called by the background checker and by CheckNow
	// whenever a newer version than the current one is discovered. It may be
	// called from a background goroutine, so implementations must be
	// concurrency-safe.
	OnUpdateAvailable func(status Status)

	// BeforeRestart is called right before the process is replaced during
	// Apply. It gives the host a chance to close database connections, stop
	// background workers and flush logs. Returning an error aborts the
	// restart (the already-swapped binary stays in place and will be used on
	// the next manual start).
	BeforeRestart func() error
}

// Config configures an Updater. CurrentVersion, RepoOwner and RepoName are
// required; everything else has sensible defaults.
type Config struct {
	// CurrentVersion is the version of the running binary (e.g. "1.4.2").
	CurrentVersion string

	// RepoOwner and RepoName identify the GitHub repository to query, e.g.
	// "iAHTOH" and "go-selfupdater".
	RepoOwner string
	RepoName  string

	// AssetPrefix is the prefix of the release asset filename used to locate
	// the correct archive for the current OS/arch, e.g. "eopds" for assets
	// named "eopds_1.4.2_linux_amd64.tar.gz". Optional; when empty the
	// go-selfupdate default naming is used.
	AssetPrefix string

	// CheckInterval is how often the background checker runs. Zero means
	// DefaultCheckInterval.
	CheckInterval time.Duration

	// AllowPreRelease includes pre-releases when looking for the latest
	// version. Disabled by default.
	AllowPreRelease bool

	// Changelog controls how Status.Changelog and ReleaseInfo.Notes are
	// produced from the release body. The zero value means
	// DefaultChangelogOptions(): strip the GoReleaser footer and tidy the
	// text (drop headings, commit hashes, merge/release noise).
	Changelog ChangelogOptions

	// GitHubToken is an optional personal access token used to raise the
	// GitHub API rate limit or to access private repositories.
	GitHubToken string

	// HTTPClient is an optional HTTP client used for API calls and downloads.
	// It is mainly useful to configure a proxy or to inject a stub in tests.
	// When nil, http.DefaultClient is used.
	HTTPClient *http.Client

	// Hooks receives update callbacks. Optional.
	Hooks Hooks

	// Logger is the structured logger. When nil, slog.Default() is used.
	Logger *slog.Logger
}

// StatusReleaseLimit is the maximum number of releases kept in
// Status.RecentReleases.
const StatusReleaseLimit = 8

// ChangelogOptions controls how a release body is turned into a changelog for
// display. Every option is independent; the zero value is treated as
// DefaultChangelogOptions() so the default output is already tidy.
type ChangelogOptions struct {
	// KeepFooter keeps the GoReleaser footer (everything after the "────"
	// separator, usually update instructions). Off by default: the UI has its
	// own update instructions.
	KeepFooter bool

	// KeepHeadings keeps markdown headings ("## Changelog", "### Added").
	// Off by default: in a small UI panel they repeat the panel title.
	KeepHeadings bool

	// KeepHashes keeps commit hashes ("9fad0bec…") that GoReleaser prepends
	// to each entry. Off by default: they are noise for a human reader.
	KeepHashes bool

	// KeepMergeCommits keeps entries whose text starts with "Merge ".
	// Off by default.
	KeepMergeCommits bool

	// KeepNoise keeps release/chore noise entries ("chore(release): 1.2.3",
	// "docs:", "ci:", "test:"). Off by default.
	KeepNoise bool
}

// DefaultChangelogOptions returns the defaults used when
// Config.Changelog is the zero value: footer, headings, hashes, merge
// commits and release noise are all stripped.
func DefaultChangelogOptions() ChangelogOptions { return ChangelogOptions{} }

// ReleaseInfo is a single release entry of a release listing (for changelogs).
type ReleaseInfo struct {
	// Version is the tag with a leading "v" stripped (e.g. "0.1.6").
	Version string `json:"version"`
	// Name is the release title as set on GitHub.
	Name string `json:"name,omitempty"`
	// Notes is the changelog part of the release body (footer stripped).
	Notes string `json:"notes,omitempty"`
	// URL is the release page on GitHub.
	URL string `json:"url,omitempty"`
	// PublishedAt is the publication time.
	PublishedAt time.Time `json:"published_at,omitempty"`
	// Prerelease is set for alpha/beta/rc releases.
	Prerelease bool `json:"prerelease,omitempty"`
}

// Status is a snapshot of the updater state, safe to serialize to JSON and
// to expose over HTTP.
type Status struct {
	// CurrentVersion is the version currently running.
	CurrentVersion string `json:"current_version"`

	// LatestVersion is the most recent version found on GitHub. Empty until
	// the first successful check.
	LatestVersion string `json:"latest_version"`

	// UpdateAvailable reports whether LatestVersion is newer than
	// CurrentVersion.
	UpdateAvailable bool `json:"update_available"`

	// InContainer reports whether the process runs inside a container. In a
	// container the binary cannot be replaced in place, so only update
	// notifications are possible.
	InContainer bool `json:"in_container"`

	// CanSelfUpdate reports whether applying an update is possible in this
	// environment (not in a container and the executable is writable).
	CanSelfUpdate bool `json:"can_self_update"`

	// ReleaseURL is a link to the release page on GitHub.
	ReleaseURL string `json:"release_url,omitempty"`

	// ReleaseNotes is the release body (changelog) of the latest release.
	// GoReleaser appends a footer (update instructions) to the body after a
	// separator line; Changelog holds only the changelog part.
	ReleaseNotes string `json:"release_notes,omitempty"`

	// Changelog is ReleaseNotes without the GoReleaser footer.
	Changelog string `json:"changelog,omitempty"`

	// RecentReleases lists the newest releases, newest first (at most
	// StatusReleaseLimit entries). Filled from the release listing done for
	// the latest-version detection, so showing several changelogs costs no
	// extra API requests.
	RecentReleases []ReleaseInfo `json:"recent_releases,omitempty"`

	// LastCheckedAt is the time of the last check attempt.
	LastCheckedAt time.Time `json:"last_checked_at,omitempty"`

	// LastError is the error message of the most recent failed check, if any.
	LastError string `json:"last_error,omitempty"`
}
