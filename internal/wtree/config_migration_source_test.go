//go:build linux || darwin

package wtree

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyMigrationSourceRepeatedSnapshotsAndLockReplacement(t *testing.T) {
	_, source, _ := migrationFixture(t)
	s, err := lockLegacyMigrationSource(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for i := 0; i < 2; i++ {
		data, err := s.snapshot()
		if err != nil || len(data.snapshot.Entries) != 1 {
			t.Fatalf("snapshot %d: %v", i, err)
		}
	}
	lock := filepath.Join(source, "relay-start.lock")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.check(); err == nil {
		t.Fatal("replaced lock accepted")
	}
}

func TestLegacyMigrationSourceRemainsPinnedAfterReplacement(t *testing.T) {
	_, source, _ := migrationFixture(t)
	s, err := lockLegacyMigrationSource(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if err := os.Rename(source, source+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := s.snapshot()
	if err != nil || len(data.snapshot.Entries) != 1 {
		t.Fatalf("pinned snapshot: %v", err)
	}
	if err := s.check(); err == nil {
		t.Fatal("replaced source accepted")
	}
}
