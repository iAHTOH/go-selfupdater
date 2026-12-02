package selfupdater

import (
	"errors"
	"io/fs"
	"os"
)

// Environment describes where the process is running and whether it can
// replace its own binary.
type Environment struct {
	// InContainer is true when the process appears to run inside a container.
	InContainer bool

	// Writable is true when the directory of the running executable is
	// writable (and the executable file itself can be replaced).
	Writable bool

	// ExecPath is the absolute path of the running executable.
	ExecPath string
}

// CanSelfUpdate reports whether an in-place update is possible: we must be on
// a host (not in a container) and the executable must be writable.
func (e Environment) CanSelfUpdate() bool {
	return !e.InContainer && e.Writable
}

// Detect inspects the current environment.
func Detect() (Environment, error) {
	execPath, err := os.Executable()
	if err != nil {
		return Environment{}, err
	}
	// Resolve symlinks so that we test and later replace the real file
	// (systemd installs are often symlinked).
	if resolved, rerr := os.Readlink(execPath); rerr == nil && resolved != "" {
		execPath = resolved
	}

	return Environment{
		InContainer: inContainer(),
		Writable:    isWritable(execPath),
		ExecPath:    execPath,
	}, nil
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

func isWritable(path string) bool {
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
		dir := parentDir(path)
		return access(dir, wOK) == nil
	}
	return false
}
