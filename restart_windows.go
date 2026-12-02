//go:build windows

package selfupdater

import "os"

// restart on Windows cannot replace the running process image in place. We
// exit cleanly and rely on a supervisor (e.g. a Windows service manager,
// NSSM or a restart wrapper) to relaunch the freshly swapped binary.
func restart(execPath string, args []string) error {
	os.Exit(0)
	return nil // unreachable
}
