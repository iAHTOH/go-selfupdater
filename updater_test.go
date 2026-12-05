package selfupdater

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creativeprojects/go-selfupdate"
)

// withFakeReleases installs a fake source returning the given releases and
// restores the package-level injection points after the test.
func withFakeReleases(t *testing.T, releases []selfupdate.SourceRelease) {
	t.Helper()
	origSource := newSource
	origUpdater := newHTTPUpdater
	t.Cleanup(func() {
		newSource = origSource
		newHTTPUpdater = origUpdater
	})

	newSource = func(Config) (selfupdate.Source, error) {
		return &fakeSource{releases: releases}, nil
	}
	// Build a real updater on top of the fake source, without a checksum
	// validator (detection must not require a checksums.txt asset).
	newHTTPUpdater = func(src selfupdate.Source, _ Config) (*selfupdate.Updater, error) {
		return selfupdate.NewUpdater(selfupdate.Config{Source: src})
	}
	// Отдаём релизы и для кэша списка «Что нового» (без сети).
	origList := listReleasesForTests
	listReleasesForTests = func(Config) ([]ReleaseInfo, error) {
		out := make([]ReleaseInfo, 0, len(releases))
		for _, r := range releases {
			out = append(out, ReleaseInfo{
				Version: r.GetTagName(),
				Name:    r.GetName(),
				Notes:   Changelog(r.GetReleaseNotes()),
				URL:     r.GetURL(),
			})
		}
		return out, nil
	}
	t.Cleanup(func() { listReleasesForTests = origList })
}

// releaseWith returns a fake release tagged tag with a matching linux/amd64 asset.
func releaseWith(tag string) selfupdate.SourceRelease {
	return fakeRelease{
		id:        1,
		tag:       tag,
		name:      tag,
		notes:     "notes for " + tag,
		url:       "https://example.test/releases/" + tag,
		published: time.Now(),
		assets: []selfupdate.SourceAsset{
			fakeAsset{id: 1, name: "app_1.0.0_linux_amd64.tar.gz", url: "https://example.test/app.tar.gz"},
		},
	}
}

func newTestUpdater(t *testing.T) *Updater {
	t.Helper()
	u, err := New(Config{
		CurrentVersion: "1.0.0",
		RepoOwner:      "owner",
		RepoName:       "repo",
		AssetPrefix:    "app",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return u
}

func TestNew_RequiresConfig(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected error for empty config")
	}
}

func TestCheckNow_UpdateAvailable(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)

	var hookVersion string
	u.cfg.Hooks.OnUpdateAvailable = func(st Status) { hookVersion = st.LatestVersion }

	st, err := u.CheckNow(context.Background())
	if err != nil {
		t.Fatalf("CheckNow: %v", err)
	}
	if !st.UpdateAvailable {
		t.Fatal("expected UpdateAvailable = true")
	}
	if st.LatestVersion != "1.1.0" {
		t.Fatalf("LatestVersion = %q, want 1.1.0", st.LatestVersion)
	}
	if st.ReleaseNotes != "notes for 1.1.0" {
		t.Fatalf("ReleaseNotes = %q", st.ReleaseNotes)
	}
	if hookVersion != "1.1.0" {
		t.Fatalf("OnUpdateAvailable not called with 1.1.0 (got %q)", hookVersion)
	}
}

func TestCheckNow_UpToDate(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.0.0")})
	u := newTestUpdater(t)

	st, err := u.CheckNow(context.Background())
	if err != nil {
		t.Fatalf("CheckNow: %v", err)
	}
	if st.UpdateAvailable {
		t.Fatal("expected UpdateAvailable = false when latest == current")
	}
}

func TestCheckNow_Error(t *testing.T) {
	original := newSource
	t.Cleanup(func() { newSource = original })
	newSource = func(Config) (selfupdate.Source, error) {
		return &fakeSource{err: context.DeadlineExceeded}, nil
	}
	u := newTestUpdater(t)

	if _, err := u.CheckNow(context.Background()); err == nil {
		t.Fatal("expected error from CheckNow")
	}
	if u.Status().LastError == "" {
		t.Fatal("expected LastError to be recorded")
	}
}

func TestApply_NotWritable(t *testing.T) {
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: false, ExecPath: "/tmp/bin"}
	if err := u.Apply(context.Background()); err != ErrNotWritable {
		t.Fatalf("Apply() = %v, want ErrNotWritable", err)
	}
}

func TestApply_InContainer(t *testing.T) {
	u := newTestUpdater(t)
	u.env = Environment{InContainer: true, Writable: true, ExecPath: "/tmp/bin"}
	if err := u.Apply(context.Background()); err != ErrInContainer {
		t.Fatalf("Apply() = %v, want ErrInContainer", err)
	}
}

func TestApply_NoUpdate(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.0.0")})
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}
	if err := u.Apply(context.Background()); err != ErrNoUpdate {
		t.Fatalf("Apply() = %v, want ErrNoUpdate", err)
	}
}

func TestApply_Success(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}

	var applied atomic.Bool
	var beforeRestart atomic.Bool
	restarted := make(chan struct{}, 1)

	u.applyToFunc = func(_ context.Context, rel *selfupdate.Release, path string) error {
		applied.Store(true)
		if path != "/tmp/bin" {
			t.Errorf("applyTo path = %q, want /tmp/bin", path)
		}
		return nil
	}
	u.cfg.Hooks.BeforeRestart = func() error { beforeRestart.Store(true); return nil }
	u.restartFunc = func(string, []string) error {
		select {
		case restarted <- struct{}{}:
		default:
		}
		return nil
	}

	if err := u.Apply(context.Background()); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !applied.Load() {
		t.Fatal("applyToFunc was not called")
	}
	if !beforeRestart.Load() {
		t.Fatal("BeforeRestart hook was not called")
	}
	if u.Status().UpdateAvailable {
		t.Fatal("UpdateAvailable should be false after successful apply")
	}

	select {
	case <-restarted:
	case <-time.After(3 * time.Second):
		t.Fatal("restartFunc was not called within deadline")
	}
}

func TestApply_BeforeRestartError(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}
	u.applyToFunc = func(context.Context, *selfupdate.Release, string) error { return nil }
	u.restartFunc = func(string, []string) error {
		t.Fatal("restart must not run when BeforeRestart fails")
		return nil
	}

	wantErr := context.Canceled
	u.cfg.Hooks.BeforeRestart = func() error { return wantErr }

	if err := u.Apply(context.Background()); err == nil {
		t.Fatal("expected error from failed BeforeRestart hook")
	}
}

// TestApply_Concurrent verifies that a second Apply while one is running
// returns ErrUpdateInProgress instead of racing.
func TestApply_Concurrent(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}

	started := make(chan struct{})
	release := make(chan struct{})
	u.applyToFunc = func(ctx context.Context, _ *selfupdate.Release, _ string) error {
		close(started)
		<-release
		return nil
	}
	u.restartFunc = func(string, []string) error { return nil }

	go func() { _ = u.Apply(context.Background()) }()
	<-started // first Apply is now blocked inside applyToFunc

	if err := u.Apply(context.Background()); err != ErrUpdateInProgress {
		t.Fatalf("second Apply() = %v, want ErrUpdateInProgress", err)
	}

	close(release) // let the first apply finish
}

// TestCheckNow_DuringApply verifies CheckNow returns ErrUpdateInProgress while
// an apply is in flight.
func TestCheckNow_DuringApply(t *testing.T) {
	withFakeReleases(t, []selfupdate.SourceRelease{releaseWith("1.1.0")})
	u := newTestUpdater(t)
	u.env = Environment{InContainer: false, Writable: true, ExecPath: "/tmp/bin"}

	started := make(chan struct{})
	release := make(chan struct{})
	u.applyToFunc = func(context.Context, *selfupdate.Release, string) error {
		close(started)
		<-release
		return nil
	}
	u.restartFunc = func(string, []string) error { return nil }

	go func() { _ = u.Apply(context.Background()) }()
	<-started

	if _, err := u.CheckNow(context.Background()); err != ErrUpdateInProgress {
		t.Fatalf("CheckNow() = %v, want ErrUpdateInProgress", err)
	}

	close(release)
}

// TestChangelog проверяет чистку тела релиза по умолчанию: без футера,
// заголовков, хешей, merge-коммитов и технического шума.
func TestChangelog(t *testing.T) {
	body := "## Changelog\n" +
		"* 9fad0bec38dedbc462baf4e32b90fce5de0d5d7e Merge branch 'dev': «Что нового»\n" +
		"* 8e294604a8d7c235e0c2c555c53727d098fe78ab chore(release): 0.1.7\n" +
		"* 234cde0e92496346526e05458f9661e6ef8d342f feat(ui): «Что нового» — обычная кнопка\n" +
		"\n────────────\n\n### Как обновиться\n\ndocker pull ..."
	want := "* feat(ui): «Что нового» — обычная кнопка"
	if got := Changelog(body); got != want {
		t.Fatalf("Changelog = %q, want %q", got, want)
	}
	if Changelog("фикс ролей") != "фикс ролей" {
		t.Fatal("текст без разметки должен возвращаться как есть")
	}
	if Changelog("* chore: x\n* ci: y\n") != "" {
		t.Fatal("только шум — пустой результат")
	}
}

// TestFormatChangelogOptions проверяет, что всё можно вернуть настройками.
func TestFormatChangelogOptions(t *testing.T) {
	body := "## Changelog\n* abcdef1 Merge branch 'dev': x\n* 1234567 chore(release): 1.0.1\nfoo\n────────────\nfooter"
	all := FormatChangelog(body, ChangelogOptions{
		KeepFooter: true, KeepHeadings: true, KeepHashes: true,
		KeepMergeCommits: true, KeepNoise: true,
	})
	if !strings.Contains(all, "## Changelog") || !strings.Contains(all, "abcdef1 Merge") ||
		!strings.Contains(all, "1234567 chore(release)") || !strings.Contains(all, "footer") {
		t.Fatalf("Keep* должны сохранять всё, получено %q", all)
	}
	// Маркер списка сохраняется, хеш снимается.
	if got := FormatChangelog("* abcdef1 fix: x", DefaultChangelogOptions()); got != "* fix: x" {
		t.Fatalf("got %q, want \"* fix: x\"", got)
	}
	if got := FormatChangelog("abcdef1 fix: x", DefaultChangelogOptions()); got != "fix: x" {
		t.Fatalf("got %q, want \"fix: x\"", got)
	}
}

// TestCheckNow_RecentReleases проверяет, что список релизов кэшируется для
// панели «Что нового» (несколько версий) и что футер вырезан.
func TestCheckNow_RecentReleases(t *testing.T) {
	rel := releaseWith("1.1.0")
	if fr, ok := rel.(fakeRelease); ok {
		fr.notes = "change in 1.1.0\n────────────\nfooter"
		rel = fr
	}
	withFakeReleases(t, []selfupdate.SourceRelease{rel, releaseWith("1.0.0")})
	u := newTestUpdater(t)

	st, err := u.CheckNow(context.Background())
	if err != nil {
		t.Fatalf("CheckNow: %v", err)
	}
	if len(st.RecentReleases) != 2 {
		t.Fatalf("RecentReleases = %d, want 2", len(st.RecentReleases))
	}
	if st.RecentReleases[0].Version != "1.1.0" {
		t.Fatalf("первый релиз = %q, want 1.1.0", st.RecentReleases[0].Version)
	}
	if st.RecentReleases[0].Notes != "change in 1.1.0" {
		t.Fatalf("Notes = %q", st.RecentReleases[0].Notes)
	}
	if st.Changelog != "change in 1.1.0" {
		t.Fatalf("Changelog = %q", st.Changelog)
	}
}
