//go:build linux || darwin

package wtree

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPublishMigrationRejectsWritableAncestor(t *testing.T) {
	for _, mode := range []os.FileMode{0777, 0770, 0777 | os.ModeSticky} {
		t.Run(mode.String(), func(t *testing.T) {
			if os.Geteuid() == 0 && mode&os.ModeSticky != 0 {
				t.Skip("root-owned sticky directory is trusted")
			}
			base := migrationPublishTemp(t)
			parent := filepath.Join(base, "unsafe")
			if err := os.Mkdir(parent, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, mode); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(parent, "wtree")
			called := false
			err := publishMigration(dest, publishFixture(dest), func() error { called = true; return nil })
			if err == nil || called {
				t.Fatalf("unsafe ancestor accepted: called=%v err=%v", called, err)
			}
			if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("destination: %v", err)
			}
			entries, err := os.ReadDir(parent)
			if err != nil || len(entries) != 0 {
				t.Fatalf("parent contents: %v %v", entries, err)
			}
		})
	}
}

func TestPublishMigrationRejectsAncestorACL(t *testing.T) {
	if _, err := exec.LookPath("setfacl"); err != nil {
		t.Skip("setfacl unavailable")
	}
	base := migrationPublishTemp(t)
	parent := filepath.Join(base, "acl-parent")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("setfacl", "-m", "u:12345:rwx,m::---", parent).CombinedOutput(); err != nil {
		t.Skipf("ACL unavailable: %v %s", err, output)
	}
	dest := filepath.Join(parent, "wtree")
	if err := publishMigration(dest, publishFixture(dest), func() error { return nil }); err == nil {
		t.Fatal("ancestor ACL accepted")
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination: %v", err)
	}
}

func TestPublishMigrationRejectsStageACL(t *testing.T) {
	if _, err := exec.LookPath("setfacl"); err != nil {
		t.Skip("setfacl unavailable")
	}
	base := migrationPublishTemp(t)
	dest := filepath.Join(base, "wtree")
	called := false
	var aclErr error
	err := publishMigration(dest, publishFixture(dest), func() error {
		called = true
		entries, err := os.ReadDir(base)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".wtree-migration-") {
				aclErr = exec.Command("setfacl", "-m", "d:u:12345:rwx", filepath.Join(base, entry.Name())).Run()
				return aclErr
			}
		}
		return errors.New("stage missing")
	})
	if !called {
		t.Fatalf("callback not reached: %v", err)
	}
	if aclErr != nil {
		t.Skipf("ACL unavailable: %v", aclErr)
	}
	if err == nil || !strings.Contains(err.Error(), "ACL") {
		t.Fatalf("stage ACL accepted: %v", err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination: %v", err)
	}
}

func TestPublishMigrationTLSPrivateUntilPublish(t *testing.T) {
	base := migrationPublishTemp(t)
	dest := filepath.Join(base, "wtree")
	data := publishFixture(dest)
	data.snapshot.Entries[0].Mode = 0777
	called := false
	err := publishMigration(dest, data, func() error {
		called = true
		entries, err := os.ReadDir(base)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".wtree-migration-") {
				info, err := os.Stat(filepath.Join(base, entry.Name(), "tls"))
				if err != nil {
					return err
				}
				if info.Mode().Perm() != 0700 {
					return errors.New("TLS staging not private")
				}
				return nil
			}
		}
		return errors.New("stage missing")
	})
	if err != nil || !called {
		t.Fatalf("publication: called=%v err=%v", called, err)
	}
}

func TestPublishMigrationFailsClosedOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Darwin-only ACL guard")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(base, "wtree")
	called := false
	err = publishMigration(dest, publishFixture(dest), func() error { called = true; return nil })
	if err != nil {
		if !strings.Contains(err.Error(), "cannot assess filesystem ACLs") {
			t.Fatalf("got %v", err)
		}
		if _, statErr := os.Lstat(dest); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("destination: %v", statErr)
		}
		if called {
			t.Fatal("callback reached on fail-closed path")
		}
		return
	}
	if !called {
		t.Fatal("callback not called")
	}
	if _, statErr := os.Stat(filepath.Join(dest, migrationMarker)); statErr != nil {
		t.Fatalf("expected publish result: %v", statErr)
	}
}

func TestPublishMigrationRechecksAncestorPermissions(t *testing.T) {
	base := migrationPublishTemp(t)
	parent := filepath.Join(base, "parent")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(parent, "wtree")
	err := publishMigration(dest, publishFixture(dest), func() error { return os.Chmod(parent, 0777) })
	if err == nil || !strings.Contains(err.Error(), "recheck destination ancestor") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination: %v", err)
	}
}

func migrationPublishTemp(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("publisher fails closed without Darwin ACL assessment")
	}
	p, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func publishFixture(dest string) *migrationData {
	files := map[string][]byte{"routes.json": []byte("routes data\n"), "tls/ca.key": []byte("private data\n")}
	entries := []migrationEntry{{Path: "tls", Mode: 0750, Directory: true}}
	for _, name := range []string{"routes.json", "tls/ca.key"} {
		sum := sha256.Sum256(files[name])
		entries = append(entries, migrationEntry{Path: name, Mode: 0640, SHA256: hex.EncodeToString(sum[:])})
	}
	return &migrationData{snapshot: migrationSnapshot{Version: 1, Source: "/legacy", Destination: dest, Entries: entries}, files: files}
}

func TestPublishMigrationPreservesSnapshot(t *testing.T) {
	dest := filepath.Join(migrationPublishTemp(t), "new", "parent", "wtree")
	data := publishFixture(dest)
	called := false
	if err := publishMigration(dest, data, func() error { called = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("callback not called")
	}
	for _, e := range data.snapshot.Entries {
		p := filepath.Join(dest, filepath.FromSlash(e.Path))
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if uint32(info.Mode().Perm()) != e.Mode || info.IsDir() != e.Directory {
			t.Fatalf("%s: %v", e.Path, info.Mode())
		}
		if !e.Directory {
			b, err := os.ReadFile(p)
			if err != nil || !reflect.DeepEqual(b, data.files[e.Path]) {
				t.Fatalf("%s: %q %v", e.Path, b, err)
			}
		}
	}
	marker, err := readMigrationMarker(dest)
	if err != nil || marker == nil || !reflect.DeepEqual(*marker, data.snapshot) {
		t.Fatalf("marker: %#v %v", marker, err)
	}
	info, err := os.Stat(filepath.Join(dest, migrationMarker))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("marker permissions: %v %v", info, err)
	}
}

func TestPublishMigrationNoReplace(t *testing.T) {
	dest := filepath.Join(migrationPublishTemp(t), "wtree")
	err := publishMigration(dest, publishFixture(dest), func() error {
		if err := os.Mkdir(dest, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, "keep"), []byte("untouched"), 0600)
	})
	if !errors.Is(err, unix.EEXIST) {
		t.Fatalf("want EEXIST: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dest, "keep"))
	if err != nil || string(b) != "untouched" {
		t.Fatalf("target: %q %v", b, err)
	}
}

func TestPublishMigrationConcurrentPublishers(t *testing.T) {
	dest := filepath.Join(migrationPublishTemp(t), "wtree")
	data := publishFixture(dest)
	ready := make(chan struct{}, 2)
	proceed := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			results <- publishMigration(dest, data, func() error { ready <- struct{}{}; <-proceed; return nil })
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-ready:
		case err := <-results:
			close(proceed)
			t.Fatalf("publisher failed before barrier: %v", err)
		case <-time.After(5 * time.Second):
			close(proceed)
			t.Fatal("publisher did not reach barrier")
		}
	}
	close(proceed)
	var success, conflicts int
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			success++
		} else if errors.Is(err, unix.EEXIST) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d", success, conflicts)
	}
	marker, err := readMigrationMarker(dest)
	if err != nil || marker == nil || !reflect.DeepEqual(*marker, data.snapshot) {
		t.Fatalf("marker: %#v %v", marker, err)
	}
}

func TestPublishMigrationAncestorSwap(t *testing.T) {
	base := migrationPublishTemp(t)
	parent := filepath.Join(base, "parent")
	dest := filepath.Join(parent, "wtree")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	called := false
	err := publishMigration(dest, publishFixture(dest), func() error {
		called = true
		if err := os.Rename(parent, parent+"-old"); err != nil {
			return err
		}
		return os.Mkdir(parent, 0700)
	})
	if err == nil || !called || !strings.Contains(err.Error(), "was replaced") {
		t.Fatalf("ancestor swap not rejected after callback: %v", err)
	}
	for _, p := range []string{dest, filepath.Join(parent+"-old", "wtree")} {
		if _, e := os.Lstat(p); !errors.Is(e, os.ErrNotExist) {
			t.Fatalf("unexpected target %s: %v", p, e)
		}
	}
}

func TestPublishMigrationStageSwap(t *testing.T) {
	base := migrationPublishTemp(t)
	dest := filepath.Join(base, "wtree")
	var impostor string
	err := publishMigration(dest, publishFixture(dest), func() error {
		entries, err := os.ReadDir(base)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".wtree-migration-") {
				impostor = filepath.Join(base, entry.Name())
				break
			}
		}
		if impostor == "" {
			return errors.New("stage not found")
		}
		if err := os.Rename(impostor, impostor+"-old"); err != nil {
			return err
		}
		if err := os.Mkdir(impostor, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(impostor, "keep"), []byte("untouched"), 0600)
	})
	if err == nil || !strings.Contains(err.Error(), "was replaced") {
		t.Fatalf("stage swap not rejected: %v", err)
	}
	b, e := os.ReadFile(filepath.Join(impostor, "keep"))
	if e != nil || string(b) != "untouched" {
		t.Fatalf("impostor changed: %q %v", b, e)
	}
	if _, e := os.Lstat(dest); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("destination: %v", e)
	}
}

func TestPublishMigrationStageTampering(t *testing.T) {
	for _, kind := range []string{"extra", "changed", "mode"} {
		t.Run(kind, func(t *testing.T) {
			base := migrationPublishTemp(t)
			dest := filepath.Join(base, "wtree")
			called := false
			err := publishMigration(dest, publishFixture(dest), func() error {
				called = true
				entries, err := os.ReadDir(base)
				if err != nil {
					return err
				}
				for _, e := range entries {
					if !strings.HasPrefix(e.Name(), ".wtree-migration-") {
						continue
					}
					stage := filepath.Join(base, e.Name())
					switch kind {
					case "extra":
						return os.WriteFile(filepath.Join(stage, "foreign"), []byte("keep"), 0600)
					case "changed":
						return os.WriteFile(filepath.Join(stage, "routes.json"), []byte("tamper"), 0640)
					case "mode":
						return os.Chmod(filepath.Join(stage, "tls"), 0777)
					}
				}
				return errors.New("stage not found")
			})
			expected := map[string]string{"extra": "unexpected stage entry", "changed": "metadata changed", "mode": "stage directory mode changed"}
			if err == nil || !called || !strings.Contains(err.Error(), expected[kind]) {
				t.Fatalf("tamper not rejected: %v", err)
			}
			if _, e := os.Lstat(dest); !errors.Is(e, os.ErrNotExist) {
				t.Fatalf("destination: %v", e)
			}
		})
	}
}

func TestPublishMigrationRejectsInvalidInputs(t *testing.T) {
	for _, kind := range []string{"traversal", "extra-file", "missing-file", "duplicate", "hash", "tls-parent", "destination", "symlink-parent", "callback"} {
		t.Run(kind, func(t *testing.T) {
			base := migrationPublishTemp(t)
			dest := filepath.Join(base, "parent", "wtree")
			data := publishFixture(dest)
			cb := func() error { return nil }
			switch kind {
			case "traversal":
				data.snapshot.Entries[1].Path = "../routes.json"
			case "extra-file":
				data.files["../victim"] = []byte("bad")
			case "missing-file":
				delete(data.files, "routes.json")
			case "duplicate":
				data.snapshot.Entries = append(data.snapshot.Entries, data.snapshot.Entries[1])
			case "hash":
				data.snapshot.Entries[1].SHA256 = "bad"
			case "tls-parent":
				data.snapshot.Entries = data.snapshot.Entries[1:]
			case "destination":
				data.snapshot.Destination = "/wrong"
			case "symlink-parent":
				if err := os.Symlink(base, filepath.Join(base, "parent")); err != nil {
					t.Fatal(err)
				}
			case "callback":
				cb = func() error { return errors.New("blocked") }
			}
			if err := publishMigration(dest, data, cb); err == nil {
				t.Fatal("invalid input accepted")
			}
			if _, err := os.Lstat(filepath.Join(base, "wtree")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected target: %v", err)
			}
		})
	}
}
