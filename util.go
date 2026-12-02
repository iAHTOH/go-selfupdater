package selfupdater

import "path/filepath"

// parentDir returns the directory containing path.
func parentDir(path string) string {
	return filepath.Dir(path)
}
