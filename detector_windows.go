//go:build windows

package selfupdater

import "os"

// wOK is unused on Windows; access uses a file-open probe instead.
const wOK = 0

// access on Windows approximates the writability check by trying to open the
// path for writing without truncating it. The mode argument is ignored.
func access(path string, mode uint32) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return f.Close()
}
