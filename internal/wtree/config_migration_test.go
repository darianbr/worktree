package wtree

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func migrationFixture(t *testing.T) (migrationOptions, string, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source, err := legacyDarwinConfigDir(home)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(home, ".config", "wtree")
	if err = os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(source, "routes.json"), []byte("{\"version\":1,\"routes\":[]}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return migrationOptions{goos: "darwin", home: home, probe: func() error { return nil }}, source, dest
}

func TestMigrationPreflightAndSnapshot(t *testing.T) {
	o, source, dest := migrationFixture(t)
	if err := migrationPreflight(o); err == nil || !strings.Contains(err.Error(), "migrate-config") {
		t.Fatalf("preflight: %v", err)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("destination created: %v", err)
	}
	if err := migrateConfig(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(filepath.Join(source, "routes.json"))
	b, _ := os.ReadFile(filepath.Join(dest, "routes.json"))
	if string(a) != string(b) {
		t.Fatal("content changed")
	}
	if err := os.WriteFile(filepath.Join(dest, "routes.json"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrationPreflight(o); err != nil {
		t.Fatalf("destination changes should not diverge: %v", err)
	}
	if err := os.WriteFile(filepath.Join(source, "routes.json"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrationPreflight(o); err == nil {
		t.Fatal("source divergence not detected")
	}
}

func TestMigrationRefusesExistingDestinationAndRuntime(t *testing.T) {
	for _, name := range []string{"destination", "relay-start.ticket", "relay.sock", "unknown", "symlink", "listener"} {
		t.Run(name, func(t *testing.T) {
			o, source, dest := migrationFixture(t)
			switch name {
			case "destination":
				if err := os.MkdirAll(dest, 0700); err != nil {
					t.Fatal(err)
				}
			case "listener":
				o.probe = func() error { return os.ErrExist }
			case "symlink":
				if err := os.Symlink(filepath.Join(source, "routes.json"), filepath.Join(source, "Caddyfile")); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(filepath.Join(source, name), []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := migrateConfig(context.Background(), o); err == nil {
				t.Fatal("expected refusal")
			}
			if name != "destination" {
				if _, err := os.Lstat(dest); !os.IsNotExist(err) {
					t.Fatalf("destination exists: %v", err)
				}
			}
		})
	}
}

func TestMigrationOverrideAndFresh(t *testing.T) {
	o, _, _ := migrationFixture(t)
	o.override = "/explicit"
	if err := migrationPreflight(o); err != nil {
		t.Fatal(err)
	}
	if err := migrateConfig(context.Background(), o); err == nil {
		t.Fatal("override accepted")
	}
	o = migrationOptions{goos: "darwin", home: t.TempDir()}
	if err := migrationPreflight(o); err != nil {
		t.Fatal(err)
	}
}
