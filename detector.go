package selfupdater

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Environment describes where the process is running and whether it can
// replace its own binary.
type Environment struct {
	// InContainer is true when the process appears to run inside a container.
	InContainer bool

	// Writable is true when the executable can be replaced in place: both the
	// executable file and its parent directory must be writable.
	Writable bool

	// ExecPath is the resolved absolute path of the running executable.
	ExecPath string
}

// CanSelfUpdate reports whether an in-place update is possible: we must be on
// a host (not in a container) and the executable must be replaceable.
func (e Environment) CanSelfUpdate() bool {
	return !e.InContainer && e.Writable
}

// Detect inspects the current environment.
func Detect() (Environment, error) {
	execPath, err := resolveExecutable()
	if err != nil {
		return Environment{}, err
	}

	return Environment{
		InContainer: inContainer(),
		Writable:    canReplace(execPath),
		ExecPath:    execPath,
	}, nil
}

// resolveExecutable returns the real path of the running executable with all
// symlinks resolved, so that we test and later replace the actual file
// (systemd installs and package managers often use symlinks).
func resolveExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		// If the symlink cannot be resolved (e.g. it was removed), fall back
		// to the originally reported path rather than failing hard.
		return exe, nil
	}
	return resolved, nil
}

// inContainer heuristically detects whether we run inside a container by
// checking well-known marker files and an explicit environment override.
func inContainer() bool {
	if v := os.Getenv("IN_CONTAINER"); v == "true" || v == "1" {
		return true
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return false
}

// canReplace reports whether the binary at path can be replaced in place.
//
// On Linux a running executable cannot be overwritten directly (the write
// fails with ETXTBSY). go-selfupdate therefore creates a temporary file next
// to the binary and renames it over the original. That requires the parent
// directory to be writable; the file itself may be read-only. We require BOTH
// the parent directory and the executable file to be writable, which is the
// strict condition needed for the rename to succeed.
func canReplace(path string) bool {
	if !dirWritable(filepath.Dir(path)) {
		return false
	}
	return fileWritable(path)
}

// dirWritable reports whether dir is writable by the current user.
func dirWritable(dir string) bool {
	return access(dir, wOK) == nil
}

// fileWritable reports whether the file at path (or, if it does not yet
// exist, its parent directory) is writable by the current user. It never
// modifies anything on disk.
func fileWritable(path string) bool {
	if _, err := os.Stat(path); err == nil {
		// Prefer an access-mode check against the real uid/gid.
		if access(path, wOK) == nil {
			return true
		}
		// Fall back to attempting to open for writing without truncation.
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	} else if errors.Is(err, fs.ErrNotExist) {
		// The binary does not exist yet: writability of the directory matters.
		return access(filepath.Dir(path), wOK) == nil
	}
	return false
}
