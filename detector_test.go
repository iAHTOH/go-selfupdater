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
	t.Setenv("IN_CONTAINER", "")
	// On a CI host without marker files this must be false. If the test runs
	// inside Docker the marker files exist, so only assert the override path.
}

func TestIsWritable_ExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bin")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !isWritable(path) {
		t.Fatal("expected temp file to be writable")
	}
}

func TestIsWritable_MissingFileParentDir(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist")
	if !isWritable(missing) {
		t.Fatal("expected writable temp dir to imply writable missing file")
	}
}

func TestIsWritable_ReadOnlyDir(t *testing.T) {
	dir := t.TempDir()
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	// Skip when running as root: root bypasses permission bits.
	if os.Geteuid() == 0 {
		t.Skip("running as root; permission bits are bypassed")
	}
	if isWritable(filepath.Join(ro, "bin")) {
		t.Fatal("expected read-only dir to be non-writable")
	}
}
