//go:build linux || darwin

package wtree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMigrationPreservesTLSAndMetadata(t *testing.T) {
	o, source, dest := migrationFixture(t)
	p := Paths{Dir: source, Cert: filepath.Join(source, "tls", "fullchain.pem"), Key: filepath.Join(source, "tls", "privkey.pem")}
	if _, err := ProvisionTLS(p, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Caddyfile", "port-threshold"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(name), 0640); err != nil {
			t.Fatal(err)
		}
	}
	before, err := readMigrationData(source, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = migrateConfig(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	after, err := readMigrationData(dest, false)
	if err != nil { // the destination marker is intentionally not an allowed source entry
		if !strings.Contains(err.Error(), migrationMarker) {
			t.Fatal(err)
		}
	}
	_ = after
	for _, entry := range before.snapshot.Entries {
		if entry.Directory {
			continue
		}
		src, err := os.ReadFile(filepath.Join(source, entry.Path))
		if err != nil {
			t.Fatal(err)
		}
		dst, err := os.ReadFile(filepath.Join(dest, entry.Path))
		if err != nil {
			t.Fatal(err)
		}
		if string(src) != string(dst) {
			t.Fatalf("changed %s", entry.Path)
		}
		st, err := os.Stat(filepath.Join(dest, entry.Path))
		if err != nil || uint32(st.Mode().Perm()) != entry.Mode {
			t.Fatalf("mode %s: %v %v", entry.Path, st, err)
		}
	}
	for _, name := range []string{"relay.lock", "relay-start.lock", "routes.json.lock", "relay.sock", "relay-start.ticket"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Fatalf("copied runtime %s: %v", name, err)
		}
	}
	if err := migrationPreflight(o); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationHeldLocks(t *testing.T) {
	for _, name := range []string{"relay.lock", "relay-start.lock", "routes.json.lock"} {
		t.Run(name, func(t *testing.T) {
			o, s, d := migrationFixture(t)
			fd, err := unix.Open(filepath.Join(s, name), unix.O_CREAT|unix.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
				t.Fatal(err)
			}
			defer unix.Flock(fd, unix.LOCK_UN)
			if err = migrateConfig(context.Background(), o); err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("lock: %v", err)
			}
			if _, err = os.Stat(d); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("destination: %v", err)
			}
		})
	}
}
func TestMigrationPublishRaceDoesNotClobber(t *testing.T) {
	o, _, dest := migrationFixture(t)
	o.probe = func() error {
		if err := os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, "independent"), []byte("keep"), 0600)
	}
	if err := migrateConfig(context.Background(), o); err == nil {
		t.Fatal("expected publish conflict")
	}
	b, err := os.ReadFile(filepath.Join(dest, "independent"))
	if err != nil || string(b) != "keep" {
		t.Fatalf("target changed: %q %v", b, err)
	}
	if _, err = os.Stat(filepath.Join(dest, migrationMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial marker: %v", err)
	}
}
func TestMigrationRejectsChangedSourceOrLockDuringCopy(t *testing.T) {
	for _, kind := range []string{"source", "lock"} {
		t.Run(kind, func(t *testing.T) {
			o, source, dest := migrationFixture(t)
			o.probe = func() error {
				if kind == "source" {
					return os.WriteFile(filepath.Join(source, "routes.json"), []byte(`{"version":1,"routes":[{"slug":"changed"}]}`), 0600)
				}
				p := filepath.Join(source, "relay-start.lock")
				if err := os.Remove(p); err != nil {
					return err
				}
				return os.WriteFile(p, nil, 0600)
			}
			if err := migrateConfig(context.Background(), o); err == nil {
				t.Fatal("changed source or lock accepted")
			}
			if _, err := os.Lstat(dest); !os.IsNotExist(err) {
				t.Fatalf("destination: %v", err)
			}
		})
	}
}

func TestMigrationConcurrentMigrators(t *testing.T) {
	o, _, dest := migrationFixture(t)
	entered, proceed := make(chan struct{}), make(chan struct{})
	o.probe = func() error { close(entered); <-proceed; return nil }
	result := make(chan error, 1)
	go func() { result <- migrateConfig(context.Background(), o) }()
	select {
	case <-entered:
	case err := <-result:
		t.Fatalf("first migrator returned before reaching probe: %v", err)
	case <-time.After(5 * time.Second):
		close(proceed)
		t.Fatal("first migrator did not reach probe")
	}
	other := o
	other.probe = func() error { return nil }
	if err := migrateConfig(context.Background(), other); err == nil {
		close(proceed)
		t.Fatal("concurrent migrator acquired locks")
	}
	close(proceed)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, migrationMarker)); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationInterruptedMarkerAndOverlap(t *testing.T) {
	t.Run("marker", func(t *testing.T) {
		o, _, dest := migrationFixture(t)
		if err := os.MkdirAll(dest, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, migrationMarker), []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := migrationPreflight(o); err == nil {
			t.Fatal("incomplete marker accepted")
		}
	})
	t.Run("overlap", func(t *testing.T) {
		o, s, _ := migrationFixture(t)
		o.xdg = s
		if err := migrateConfig(context.Background(), o); err == nil {
			t.Fatal("nested destination accepted")
		}
		if _, err := os.Stat(filepath.Join(s, "wtree")); !os.IsNotExist(err) {
			t.Fatalf("created nested directory: %v", err)
		}
	})
}
func TestMigrationRefusesCorruptState(t *testing.T) {
	for _, name := range []string{"routes.json", "tls/ca.pem", "tls/fullchain.pem"} {
		t.Run(name, func(t *testing.T) {
			o, s, d := migrationFixture(t)
			p := filepath.Join(s, name)
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("broken"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := migrateConfig(context.Background(), o); err == nil {
				t.Fatal("invalid data accepted")
			}
			if _, err := os.Stat(d); !os.IsNotExist(err) {
				t.Fatalf("destination: %v", err)
			}
		})
	}
}
