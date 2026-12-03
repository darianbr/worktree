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
)

func TestMigrationBootstrapDoesNotRequireMigrationACL(t *testing.T) {
	home := t.TempDir()
	o := migrationOptions{goos: "darwin", home: home, requireMigrationACL: false}
	release, err := acquireConfigMigrationLock(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestMigrationLockCoordinatesBootstrap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("WTREE_CONFIG_DIR", "")
	o := migrationOptions{goos: "darwin", home: home}
	release, err := acquireConfigMigrationLock(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := defaultDependencies(o); result <- err }()
	select {
	case err := <-result:
		t.Fatalf("bootstrap bypassed lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	source, err := legacyDarwinConfigDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "routes.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "migrate-config") {
			t.Fatalf("bootstrap error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bootstrap remained blocked")
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "wtree")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination created: %v", err)
	}
}

func TestMigrationLockCoversRegistryOpen(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("WTREE_CONFIG_DIR", "")
	o := migrationOptions{goos: "darwin", home: home}
	started, proceed := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := defaultDependenciesWithRegistryOpener(o, func(path string) (*Registry, error) {
			close(started)
			<-proceed
			return OpenRegistry(path)
		})
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("bootstrap never reached registry")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	release, err := acquireConfigMigrationLock(ctx, o)
	cancel()
	if release != nil {
		release()
	}
	close(proceed)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("migration lock not held during registry open: %v", err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bootstrap failed to finish")
	}
	release, err = acquireConfigMigrationLock(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestMigrationLockBootstrapRespectsCallerContext(t *testing.T) {
	home := t.TempDir()
	o := migrationOptions{goos: "darwin", home: home}
	release, err := acquireConfigMigrationLock(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err = defaultDependenciesWithContext(ctx, o)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("bootstrap cancellation: %v", err)
	}
}

func TestMigrationLockWaitReplacementAndCancel(t *testing.T) {
	home := t.TempDir()
	o := migrationOptions{goos: "darwin", home: home}
	release, err := acquireConfigMigrationLock(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if r, err := acquireConfigMigrationLock(ctx, o); !errors.Is(err, context.DeadlineExceeded) {
		if r != nil {
			r()
		}
		t.Fatalf("cancel: %v", err)
	}
	result := make(chan error, 1)
	go func() {
		r, err := acquireConfigMigrationLock(context.Background(), o)
		if r != nil {
			r()
		}
		result <- err
	}()
	time.Sleep(100 * time.Millisecond)
	name := filepath.Join(home, ".wtree-migration.lock")
	if err := os.Rename(name, name+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("replacement not detected")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiter blocked")
	}
}

func TestMigrationLockRejectsUnsafeFilesAndParents(t *testing.T) {
	for _, kind := range []string{"symlink", "mode", "directory", "unsafe-parent", "outside-home-destination"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			o := migrationOptions{goos: "darwin", home: home}
			name := filepath.Join(home, ".wtree-migration.lock")
			switch kind {
			case "symlink":
				if err := os.Symlink(filepath.Join(home, "target"), name); err != nil {
					t.Fatal(err)
				}
			case "mode":
				if err := os.WriteFile(name, nil, 0644); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(name, 0700); err != nil {
					t.Fatal(err)
				}
			case "unsafe-parent":
				if err := os.Chmod(home, 0777); err != nil {
					t.Fatal(err)
				}
			case "outside-home-destination":
				o.home = filepath.Join(home, "wtree")
				if err := os.Mkdir(o.home, 0700); err != nil {
					t.Fatal(err)
				}
				o.xdg = home
			}
			r, err := acquireConfigMigrationLock(context.Background(), o)
			if r != nil {
				r()
			}
			if err == nil {
				t.Fatal("unsafe lock accepted")
			}
		})
	}
}

func TestMigrationLockSafeHomeSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	a, err := acquireConfigMigrationLock(context.Background(), migrationOptions{goos: "darwin", home: link})
	if err != nil {
		t.Fatal(err)
	}
	defer a()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	b, err := acquireConfigMigrationLock(ctx, migrationOptions{goos: "darwin", home: target})
	if b != nil {
		b()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("aliases did not coordinate: %v", err)
	}
}
