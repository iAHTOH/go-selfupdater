package selfupdater

import "errors"

var (
	// ErrInContainer is returned by Apply when the process runs inside a
	// container and therefore cannot replace its own binary.
	ErrInContainer = errors.New("self-updater: cannot self-update inside a container")

	// ErrNotWritable is returned by Apply when the executable (or its
	// directory) is not writable by the current user.
	ErrNotWritable = errors.New("self-updater: executable is not writable")

	// ErrNoUpdate is returned by Apply when no update is available.
	ErrNoUpdate = errors.New("self-updater: no update available")

	// ErrUpdateInProgress is returned by Apply (and CheckNow) when another
	// update operation is already running.
	ErrUpdateInProgress = errors.New("self-updater: update already in progress")

	// ErrNotConfigured is returned when a required Config field is missing.
	ErrNotConfigured = errors.New("self-updater: config is incomplete (need CurrentVersion, RepoOwner, RepoName)")
)
