//go:build !windows

package selfupdater

import "syscall"

// wOK is the POSIX write-access bit for access(2).
const wOK = 2 // unix W_OK

// access reports whether the current user has the given permission bits for
// path, using the POSIX access(2) check.
func access(path string, mode uint32) error {
	return syscall.Access(path, mode)
}
