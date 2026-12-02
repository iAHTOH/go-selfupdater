//go:build !windows

package selfupdater

import (
	"os"
	"syscall"
)

// restart replaces the current process image with the executable at execPath
// using exec(2). On success this function does not return: the process keeps
// the same PID and systemd (or any supervisor) sees no restart.
func restart(execPath string, args []string) error {
	return syscall.Exec(execPath, args, os.Environ())
}
