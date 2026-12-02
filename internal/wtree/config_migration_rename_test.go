//go:build linux || darwin

package wtree

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// Publication must not replace an independent destination, even when both
// source and destination directories are empty.
func TestMigrationRenameAtNoReplace(t *testing.T) {
	parent := t.TempDir()
	for _, name := range []string{"stage", "destination"} {
		if err := os.Mkdir(filepath.Join(parent, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := renameNoReplaceAt(fd, "stage", fd, "destination"); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("expected destination conflict, got %v", err)
	}
	for _, name := range []string{"stage", "destination"} {
		if _, err := os.Stat(filepath.Join(parent, name)); err != nil {
			t.Fatalf("%s lost: %v", name, err)
		}
	}
}

// The caller must additionally verify that the pinned parent is still named
// by the intended path; the rename itself never follows a replacement path.
func TestMigrationRenameAtUsesPinnedParent(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "parent")
	moved := filepath.Join(base, "moved")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(parent, "stage"), 0700); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := os.Rename(parent, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := renameNoReplaceAt(fd, "stage", fd, "destination"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(moved, "destination")); err != nil {
		t.Fatalf("pinned directory not updated: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(parent, "destination")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("replacement directory updated: %v", err)
	}
}
