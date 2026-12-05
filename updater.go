package selfupdater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/creativeprojects/go-selfupdate"
)

// newSource builds the underlying release source (GitHub API). It is a
// package variable so tests can replace it with a fake selfupdate.Source.
var newSource = func(cfg Config) (selfupdate.Source, error) {
	return selfupdate.NewGitHubSource(selfupdate.GitHubConfig{
		APIToken: cfg.GitHubToken,
	})
}

// newHTTPUpdater builds a *selfupdate.Updater configured for cfg. It is a
// package variable for the same reason as newSource.
var newHTTPUpdater = func(src selfupdate.Source, cfg Config) (*selfupdate.Updater, error) {
	filters := []string{}
	if cfg.AssetPrefix != "" {
		// Match assets that start with the prefix so unrelated artifacts in
		// the same release (sbom, signatures, ...) are ignored.
		filters = append(filters, "^"+regexpQuote(cfg.AssetPrefix)+".*")
	}
	return selfupdate.NewUpdater(selfupdate.Config{
		Source:     src,
		Prerelease: cfg.AllowPreRelease,
		Filters:    filters,
		Validator:  &selfupdate.ChecksumValidator{UniqueFilename: "checksums.txt"},
	})
}

// httpSource wraps an underlying selfupdate.Source and downloads release
// assets through an application-provided *http.Client (Config.HTTPClient),
// so proxies and timeouts configured for the host application also apply to
// binary downloads. Release listing is delegated to the wrapped source.
type httpSource struct {
	inner  selfupdate.Source
	client *http.Client
}

// ListReleases delegates to the wrapped source.
func (s *httpSource) ListReleases(ctx context.Context, repo selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	return s.inner.ListReleases(ctx, repo)
}

// DownloadReleaseAsset downloads the requested asset (or validation asset)
// using the configured HTTP client.
func (s *httpSource) DownloadReleaseAsset(ctx context.Context, rel *selfupdate.Release, assetID int64) (io.ReadCloser, error) {
	if rel == nil {
		return nil, errors.New("nil release")
	}
	var url string
	switch assetID {
	case rel.AssetID:
		url = rel.AssetURL
	case rel.ValidationAssetID:
		url = rel.ValidationAssetURL
	default:
		// Fall back to the primary asset for unknown IDs.
		url = rel.AssetURL
	}
	if url == "" {
		return nil, fmt.Errorf("asset %d: empty download URL", assetID)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create download request: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download asset: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download asset: unexpected status %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// Updater checks for and applies updates. It is safe for concurrent use.
type Updater struct {
	cfg Config
	log *slog.Logger

	mu     sync.RWMutex
	status Status

	// env is the detected runtime environment, computed once in New.
	env Environment

	// applying is set while Apply is running, to reject concurrent applies
	// (e.g. a double click in the UI).
	applying atomic.Bool
	// checking is set while a CheckNow is in flight, to avoid overlapping
	// checks from the background loop and manual requests.
	checking atomic.Bool

	// restartFunc performs the process restart. Overridable in tests.
	restartFunc func(execPath string, args []string) error
	// applyToFunc replaces the binary at path. Overridable in tests.
	applyToFunc func(ctx context.Context, rel *selfupdate.Release, path string) error
	// detectLatestFunc finds the latest release. Overridable in tests.
	detectLatestFunc func(ctx context.Context, up *selfupdate.Updater, slug selfupdate.RepositorySlug) (*selfupdate.Release, bool, error)
	// listReleasesFunc lists published releases for the changelog panel.
	// Overridable in tests. Returned newest first.
	listReleasesFunc func(ctx context.Context) ([]ReleaseInfo, error)
}

// New creates an Updater from cfg, validating required fields and detecting
// the runtime environment.
func New(cfg Config) (*Updater, error) {
	if cfg.CurrentVersion == "" || cfg.RepoOwner == "" || cfg.RepoName == "" {
		return nil, ErrNotConfigured
	}
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = DefaultCheckInterval
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}

	env, err := Detect()
	if err != nil {
		return nil, fmt.Errorf("detect environment: %w", err)
	}

	u := &Updater{
		cfg:         cfg,
		log:         log,
		env:         env,
		restartFunc: restart,
	}
	u.status = Status{
		CurrentVersion: cfg.CurrentVersion,
		InContainer:    env.InContainer,
		CanSelfUpdate:  env.CanSelfUpdate(),
	}
	return u, nil
}

// client returns the HTTP client to use, falling back to http.DefaultClient.
func (u *Updater) client() *http.Client {
	if u.cfg.HTTPClient != nil {
		return u.cfg.HTTPClient
	}
	return http.DefaultClient
}

// Status returns the cached status snapshot.
func (u *Updater) Status() Status {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.status
}

// CheckNow performs a synchronous update check and updates the cached status.
// It returns ErrUpdateInProgress when another check or apply is running.
func (u *Updater) CheckNow(ctx context.Context) (Status, error) {
	if u.applying.Load() {
		return u.Status(), ErrUpdateInProgress
	}
	if !u.checking.CompareAndSwap(false, true) {
		return u.Status(), ErrUpdateInProgress
	}
	defer u.checking.Store(false)

	rel, err := u.fetchLatest(ctx)
	if err != nil {
		u.mu.Lock()
		u.status.LastCheckedAt = time.Now()
		u.status.LastError = err.Error()
		st := u.status
		u.mu.Unlock()
		return st, err
	}

	// Кэш списка релизов переживает пересборку статуса (панель «Что нового»).
	u.mu.RLock()
	recent := u.status.RecentReleases
	u.mu.RUnlock()

	st := u.buildStatus(rel)
	st.RecentReleases = recent
	u.mu.Lock()
	u.status = st
	u.mu.Unlock()

	if st.UpdateAvailable && u.cfg.Hooks.OnUpdateAvailable != nil {
		u.cfg.Hooks.OnUpdateAvailable(st)
	}
	return st, nil
}

// Start launches the background checker. It checks once shortly after start
// and then every CheckInterval until ctx is cancelled. It returns immediately.
func (u *Updater) Start(ctx context.Context) {
	go u.loop(ctx)
}

func (u *Updater) loop(ctx context.Context) {
	// Small initial delay to avoid competing with application startup.
	const initialDelay = 10 * time.Second
	select {
	case <-ctx.Done():
		return
	case <-time.After(initialDelay):
	}

	ticker := time.NewTicker(u.cfg.CheckInterval)
	defer ticker.Stop()

	u.runCheck(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			u.runCheck(ctx)
		}
	}
}

func (u *Updater) runCheck(ctx context.Context) {
	// Bound a single check to the interval so a hung request cannot block the
	// loop forever.
	checkCtx, cancel := context.WithTimeout(ctx, u.cfg.CheckInterval)
	defer cancel()
	if _, err := u.CheckNow(checkCtx); err != nil && !errors.Is(err, ErrUpdateInProgress) {
		u.log.Warn("self-update check failed", "error", err)
	}
}

// Apply downloads, verifies and swaps the running binary with the latest
// release, then schedules a restart. It returns ErrInContainer or
// ErrNotWritable when the environment does not allow an in-place update,
// ErrNoUpdate when there is nothing to apply, and ErrUpdateInProgress when an
// apply is already running.
//
// Apply returns as soon as the binary has been replaced; the actual restart is
// performed from a short-lived goroutine after Apply returns, so an HTTP
// handler can still write its response before the process image is replaced.
// The BeforeRestart hook runs synchronously before the restart is scheduled;
// if it returns an error, the restart is aborted and the error is returned.
func (u *Updater) Apply(ctx context.Context) error {
	if !u.env.CanSelfUpdate() {
		if u.env.InContainer {
			return ErrInContainer
		}
		return ErrNotWritable
	}
	if !u.applying.CompareAndSwap(false, true) {
		return ErrUpdateInProgress
	}
	// On success we never clear applying: the process is about to be replaced.
	// On any error we must release the flag so a retry is possible.
	releaseOnError := true
	defer func() {
		if releaseOnError {
			u.applying.Store(false)
		}
	}()

	rel, err := u.fetchLatest(ctx)
	if err != nil {
		return err
	}
	if rel == nil || !rel.GreaterThan(u.cfg.CurrentVersion) {
		return ErrNoUpdate
	}

	if err := u.applyBinary(ctx, rel); err != nil {
		return err
	}

	u.mu.Lock()
	u.status.LatestVersion = rel.Version()
	u.status.UpdateAvailable = false
	u.mu.Unlock()

	if u.cfg.Hooks.BeforeRestart != nil {
		if err := u.cfg.Hooks.BeforeRestart(); err != nil {
			return fmt.Errorf("before restart: %w", err)
		}
	}

	// Schedule the restart after the caller has had a chance to respond.
	releaseOnError = false
	execPath := u.env.ExecPath
	args := os.Args
	go func() {
		time.Sleep(500 * time.Millisecond)
		u.log.Info("restarting for self-update", "path", execPath)
		if err := u.restartFunc(execPath, args); err != nil {
			u.log.Error("restart failed", "error", err)
		}
	}()

	return nil
}

// fetchLatest resolves the latest release (or nil when none is newer) and
// refreshes the cached release listing used for changelogs.
func (u *Updater) fetchLatest(ctx context.Context) (*selfupdate.Release, error) {
	inner, err := newSource(u.cfg)
	if err != nil {
		return nil, fmt.Errorf("build source: %w", err)
	}
	src := selfupdate.Source(&httpSource{inner: inner, client: u.client()})

	up, err := newHTTPUpdater(src, u.cfg)
	if err != nil {
		return nil, fmt.Errorf("build updater: %w", err)
	}
	slug := selfupdate.ParseSlug(u.cfg.RepoOwner + "/" + u.cfg.RepoName)

	detect := u.detectLatestFunc
	if detect == nil {
		detect = func(ctx context.Context, up *selfupdate.Updater, slug selfupdate.RepositorySlug) (*selfupdate.Release, bool, error) {
			return up.DetectLatest(ctx, slug)
		}
	}
	rel, found, err := detect(ctx, up, slug)
	if err != nil {
		return nil, fmt.Errorf("detect latest: %w", err)
	}
	if !found || rel == nil {
		return nil, nil
	}
	u.refreshReleases(ctx)
	return rel, nil
}

// refreshReleases updates the cached release listing used by the changelog
// panel. Failures are not fatal: a missing changelog must not break the
// update check itself, so errors are only logged.
func (u *Updater) refreshReleases(ctx context.Context) {
	list := u.listReleasesFunc
	if list == nil {
		list = u.fetchReleases
	}
	rels, err := list(ctx)
	if err != nil {
		u.log.Warn("list releases", "error", err)
		return
	}
	if len(rels) == 0 {
		return
	}
	u.mu.Lock()
	u.status.RecentReleases = rels
	u.mu.Unlock()
}

// listReleasesForTests — подмена источника списка релизов в тестах.
// nil в продакшене (список запрашивается у GitHub).
var listReleasesForTests func(Config) ([]ReleaseInfo, error)

// fetchReleases lists published releases (newest first) for the changelog
// panel, honoring Config.AllowPreRelease and StatusReleaseLimit.
func (u *Updater) fetchReleases(ctx context.Context) ([]ReleaseInfo, error) {
	if listReleasesForTests != nil {
		return listReleasesForTests(u.cfg)
	}
	inner, err := newSource(u.cfg)
	if err != nil {
		return nil, fmt.Errorf("build source: %w", err)
	}
	slug := selfupdate.ParseSlug(u.cfg.RepoOwner + "/" + u.cfg.RepoName)
	rels, err := inner.ListReleases(ctx, slug)
	if err != nil {
		return nil, fmt.Errorf("list releases: %w", err)
	}
	out := make([]ReleaseInfo, 0, len(rels))
	for _, r := range rels {
		if r == nil || r.GetDraft() {
			continue
		}
		pre := r.GetPrerelease()
		if pre && !u.cfg.AllowPreRelease {
			continue
		}
		out = append(out, ReleaseInfo{
			Version:     strings.TrimPrefix(r.GetTagName(), "v"),
			Name:        r.GetName(),
			Notes:       FormatChangelog(r.GetReleaseNotes(), u.cfg.Changelog),
			URL:         r.GetURL(),
			PublishedAt: r.GetPublishedAt(),
			Prerelease:  pre,
		})
		if len(out) >= StatusReleaseLimit {
			break
		}
	}
	return out, nil
}

// applyBinary downloads and replaces the binary with the release rel.
func (u *Updater) applyBinary(ctx context.Context, rel *selfupdate.Release) error {
	if u.applyToFunc != nil {
		u.log.Info("applying self-update", "version", rel.Version(), "path", u.env.ExecPath)
		return u.applyToFunc(ctx, rel, u.env.ExecPath)
	}

	inner, err := newSource(u.cfg)
	if err != nil {
		return fmt.Errorf("build source: %w", err)
	}
	src := selfupdate.Source(&httpSource{inner: inner, client: u.client()})
	up, err := newHTTPUpdater(src, u.cfg)
	if err != nil {
		return fmt.Errorf("build updater: %w", err)
	}
	u.log.Info("applying self-update", "version", rel.Version(), "path", u.env.ExecPath)
	return up.UpdateTo(ctx, rel, u.env.ExecPath)
}

func (u *Updater) buildStatus(rel *selfupdate.Release) Status {
	st := Status{
		CurrentVersion: u.cfg.CurrentVersion,
		InContainer:    u.env.InContainer,
		CanSelfUpdate:  u.env.CanSelfUpdate(),
		LastCheckedAt:  time.Now(),
	}
	if rel == nil {
		return st
	}
	st.LatestVersion = rel.Version()
	st.UpdateAvailable = rel.GreaterThan(u.cfg.CurrentVersion)
	st.ReleaseURL = rel.URL
	st.ReleaseNotes = rel.ReleaseNotes
	st.Changelog = FormatChangelog(rel.ReleaseNotes, u.cfg.Changelog)
	return st
}

// footerSeparator — строка-разделитель, которой GoReleaser отделяет футер
// релиза (инструкции по обновлению, см. .goreleaser.yaml → release.footer).
const footerSeparator = "────────────"

// hashPrefixRe matches the short commit hash GoReleaser puts in front of every
// changelog entry ("* 9fad0be fix: ...").
var hashPrefixRe = regexp.MustCompile(`^\s*([*+-]\s+)?[0-9a-f]{7,40}\s+`)

// Changelog returns the changelog of a release body using the default options
// (footer, headings, commit hashes, merge commits and release noise are
// stripped). See FormatChangelog for the configurable version.
func Changelog(body string) string {
	return FormatChangelog(body, DefaultChangelogOptions())
}

// FormatChangelog turns a release body into a human-readable changelog,
// dropping everything that carries no information for a reader: the
// GoReleaser footer, markdown headings, commit hashes before each entry,
// merge commits and release/chore noise (unless opts keeps them).
//
// List markers are preserved, so a UI can render the result as a plain
// pre-formatted block and still get a tidy list. When every entry is filtered
// out the result is empty.
func FormatChangelog(body string, opts ChangelogOptions) string {
	if !opts.KeepFooter {
		body = stripFooter(body)
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		if !opts.KeepHeadings && strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !opts.KeepHashes {
			// "9fad0be fix: x" или "* 9fad0be fix: x" — снимаем хеш,
			// маркер списка оставляем.
			if loc := hashPrefixRe.FindStringIndex(trimmed); loc != nil {
				marker := ""
				if m := hashPrefixRe.FindStringSubmatch(trimmed); len(m) > 1 {
					marker = strings.TrimSpace(m[1])
				}
				rest := strings.TrimSpace(trimmed[loc[1]:])
				if marker != "" {
					trimmed = marker + " " + rest
				} else {
					trimmed = rest
				}
			}
		}
		if isChangelogNoise(trimmed, opts) {
			continue
		}
		out = append(out, trimmed)
	}
	return tidyBlankLines(out)
}

// isChangelogNoise reports whether a changelog entry should be dropped:
// merge commits and release/technical noise unless opts keeps them.
func isChangelogNoise(entry string, opts ChangelogOptions) bool {
	text := strings.TrimLeft(entry, "*+- \t")
	lower := strings.ToLower(text)
	if !opts.KeepMergeCommits && strings.HasPrefix(lower, "merge ") {
		return true
	}
	if opts.KeepNoise {
		return false
	}
	for _, prefix := range []string{"chore(release)", "chore:", "docs:", "ci:", "test:", "build:"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// stripFooter cuts the GoReleaser footer off a release body.
func stripFooter(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, footerSeparator) {
			idx := strings.Index(body, line)
			if idx <= 0 {
				return ""
			}
			return body[:idx]
		}
	}
	return body
}

// tidyBlankLines collapses runs of blank lines and trims the edges.
func tidyBlankLines(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" && len(out) > 0 && out[len(out)-1] == "" {
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[0] == "" {
		out = out[1:]
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// regexpQuote escapes meta-characters so asset prefix matching is literal.
func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '.', '+', '*', '?', '(', ')', '[', ']', '{', '}', '^', '$', '|', '\\':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
