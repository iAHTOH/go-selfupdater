package selfupdater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/creativeprojects/go-selfupdate"
)

// newSource builds the release source. It is a package variable so tests can
// replace it with a fake selfupdate.Source backed by an httptest server.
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

// Updater checks for and applies updates. It is safe for concurrent use.
type Updater struct {
	cfg Config
	log *slog.Logger

	mu     sync.RWMutex
	status Status

	// env is the detected runtime environment, computed once in New.
	env Environment

	// applying guards against concurrent Apply and restart requests.
	applying  bool
	applyDone chan struct{}

	// restartFunc performs the process restart. Overridable in tests.
	restartFunc func(execPath string, args []string) error
	// applyToFunc replaces the binary at path. Overridable in tests.
	applyToFunc func(ctx context.Context, rel *selfupdate.Release, path string) error
	// detectLatestFunc finds the latest release. Overridable in tests.
	detectLatestFunc func(ctx context.Context, up *selfupdate.Updater, slug selfupdate.RepositorySlug) (*selfupdate.Release, bool, error)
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

// Status returns the cached status snapshot.
func (u *Updater) Status() Status {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.status
}

// CheckNow performs a synchronous update check and updates the cached status.
func (u *Updater) CheckNow(ctx context.Context) (Status, error) {
	rel, err := u.fetchLatest(ctx)
	if err != nil {
		u.mu.Lock()
		u.status.LastCheckedAt = time.Now()
		u.status.LastError = err.Error()
		st := u.status
		u.mu.Unlock()
		return st, err
	}

	st := u.buildStatus(rel)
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
	if _, err := u.CheckNow(checkCtx); err != nil {
		u.log.Warn("self-update check failed", "error", err)
	}
}

// Apply downloads, verifies and swaps the running binary with the latest
// release, then schedules a restart. It returns ErrInContainer or
// ErrNotWritable when the environment does not allow an in-place update, and
// ErrNoUpdate when there is nothing to apply.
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

	u.mu.Lock()
	if u.applying {
		u.mu.Unlock()
		return errors.New("self-updater: apply already in progress")
	}
	u.applying = true
	u.applyDone = make(chan struct{})
	done := u.applyDone
	u.mu.Unlock()

	restartErr := func() error {
		defer close(done)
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
		return nil
	}()

	if restartErr != nil {
		u.mu.Lock()
		u.applying = false
		u.mu.Unlock()
		return restartErr
	}

	// Schedule the restart after the caller has had a chance to respond.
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

// fetchLatest resolves the latest release (or nil when none is newer).
func (u *Updater) fetchLatest(ctx context.Context) (*selfupdate.Release, error) {
	src, err := newSource(u.cfg)
	if err != nil {
		return nil, fmt.Errorf("build source: %w", err)
	}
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
	return rel, nil
}

// applyBinary downloads and replaces the binary with the release rel.
func (u *Updater) applyBinary(ctx context.Context, rel *selfupdate.Release) error {
	apply := u.applyToFunc
	if apply == nil {
		apply = func(ctx context.Context, rel *selfupdate.Release, path string) error {
			src, err := newSource(u.cfg)
			if err != nil {
				return err
			}
			up, err := newHTTPUpdater(src, u.cfg)
			if err != nil {
				return err
			}
			return up.UpdateTo(ctx, rel, path)
		}
	}
	u.log.Info("applying self-update", "version", rel.Version(), "path", u.env.ExecPath)
	return apply(ctx, rel, u.env.ExecPath)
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
	return st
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
