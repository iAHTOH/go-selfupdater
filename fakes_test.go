package selfupdater

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/creativeprojects/go-selfupdate"
)

// fakeSource is a selfupdate.Source that serves a fixed list of releases,
// allowing tests to exercise the real detect logic without network access.
type fakeSource struct {
	releases []selfupdate.SourceRelease
	err      error
}

func (f *fakeSource) ListReleases(_ context.Context, _ selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.releases, nil
}

func (f *fakeSource) DownloadReleaseAsset(_ context.Context, _ *selfupdate.Release, _ int64) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

// fakeAsset implements selfupdate.SourceAsset.
type fakeAsset struct {
	id   int64
	name string
	size int
	url  string
}

func (a fakeAsset) GetID() int64                  { return a.id }
func (a fakeAsset) GetName() string               { return a.name }
func (a fakeAsset) GetSize() int                  { return a.size }
func (a fakeAsset) GetBrowserDownloadURL() string { return a.url }

// fakeRelease implements selfupdate.SourceRelease.
type fakeRelease struct {
	id         int64
	tag        string
	name       string
	notes      string
	url        string
	prerelease bool
	published  time.Time
	assets     []selfupdate.SourceAsset
}

func (r fakeRelease) GetID() int64                        { return r.id }
func (r fakeRelease) GetTagName() string                  { return r.tag }
func (r fakeRelease) GetDraft() bool                      { return false }
func (r fakeRelease) GetPrerelease() bool                 { return r.prerelease }
func (r fakeRelease) GetPublishedAt() time.Time           { return r.published }
func (r fakeRelease) GetReleaseNotes() string             { return r.notes }
func (r fakeRelease) GetName() string                     { return r.name }
func (r fakeRelease) GetURL() string                      { return r.url }
func (r fakeRelease) GetAssets() []selfupdate.SourceAsset { return r.assets }
