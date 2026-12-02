package selfupdater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvironment_CanSelfUpdate(t *testing.T) {
	tests := []struct {
		name        string
		inContainer bool
		writable    bool
		want        bool
	}{
		{"host writable", false, true, true},
		{"host read-only", false, false, false},
		{"container writable", true, true, false},
		{"container read-only", true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Environment{InContainer: tt.inContainer, Writable: tt.writable}
			if got := e.CanSelfUpdate(); got != tt.want {
				t.Fatalf("CanSelfUpdate() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInContainer_EnvOverride(t *testing.T) {
	t.Setenv("IN_CONTAINER", "true")
	if !inContainer() {
		t.Fatal("expected inContainer() = true with IN_CONTAINER=true")
	}
}

func TestFileWritable_ExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bin")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !fileWritable(path) {
		t.Fatal("expected temp file to be writable")
	}
}

func TestFileWritable_MissingFileParentDir(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist")
	if !fileWritable(missing) {
		t.Fatal("expected writable temp dir to imply writable missing file")
	}
}

func TestDirWritable(t *testing.T) {
	dir := t.TempDir()
	if !dirWritable(dir) {
		t.Fatal("expected temp dir to be writable")
	}
}

// TestCanReplace_ReadOnlyDir covers the key requirement: a writable
// executable inside a non-writable directory cannot be replaced in place
// (rename would fail), so canReplace must return false.
func TestCanReplace_ReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; permission bits are bypassed")
	}
	base := t.TempDir()
	ro := filepath.Join(base, "ro")
	if err := os.Mkdir(ro, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a writable file first, then lock the directory down: the file
	// mode is 0666 so only the directory blocks the rename.
	bin := filepath.Join(ro, "bin")
	if err := os.WriteFile(bin, []byte("x"), 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if canReplace(bin) {
		t.Fatal("canReplace must be false when the parent directory is not writable")
	}
}

func TestCanReplace_WritableDirAndFile(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !canReplace(bin) {
		t.Fatal("expected canReplace true for writable dir and file")
	}
}

// TestCanReplace_ReadOnlyFileWritableDir documents that a read-only file is
// still rejected by our strict policy (both file and dir must be writable).
func TestCanReplace_ReadOnlyFileWritableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; permission bits are bypassed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.WriteFile(bin, []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bin, 0o600) })
	if canReplace(bin) {
		t.Fatal("canReplace must be false when the executable itself is not writable")
	}
}
