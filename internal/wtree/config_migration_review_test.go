//go:build linux || darwin

package wtree

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestMigrationRejectsInvalidRegistryWithoutMutation(t *testing.T) {
	bad := []string{
		`{"version":1,"routes":[{"slug":"","port":1,"worktree":"/work"}]}`,
		`{"version":1,"routes":[{"slug":"BAD","port":1,"worktree":"/work"}]}`,
		`{"version":1,"routes":[{"slug":"ok","port":0,"worktree":"/work"}]}`,
		`{"version":1,"routes":[{"slug":"ok","port":65536,"worktree":"/work"}]}`,
		`{"version":1,"routes":[{"slug":"ok","port":1,"worktree":"relative"}]}`,
		`{"version":1,"routes":[{"slug":"ok","port":1,"worktree":"/work"},{"slug":"ok","port":2,"worktree":"/work"}]}`,
		`{"version":1,"routes":[{"slug":"ok","port":1,"worktree":"/work","other":1}]}`,
		`{"version":1,"routes":[],"other":1}`,
		`{"version":1,"version":1,"routes":[]}`,
		`{"version":1}`,
	}
	for _, input := range bad {
		t.Run(input, func(t *testing.T) {
			o, s, d := migrationFixture(t)
			if err := os.WriteFile(filepath.Join(s, "routes.json"), []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			data, err := readMigrationData(s, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateMigrationData(data); err == nil {
				t.Fatal("validator accepted invalid registry")
			}
			if err := migrateConfig(context.Background(), o); err == nil {
				t.Fatal("invalid registry accepted")
			}
			names, err := os.ReadDir(s)
			if err != nil {
				t.Fatal(err)
			}
			if len(names) != 1 || names[0].Name() != "routes.json" {
				t.Fatalf("source mutated: %v", names)
			}
			if _, err := os.Lstat(filepath.Dir(d)); !os.IsNotExist(err) {
				t.Fatalf("destination parent created: %v", err)
			}
		})
	}
}

func TestMigrationValidRegistryValidation(t *testing.T) {
	input := []byte("{\"version\":1,\"routes\":[{\"slug\":\"web-1\",\"port\":65535,\"worktree\":\"/work/tree\"}]}\n")
	data := &migrationData{files: map[string][]byte{"routes.json": input}}
	if err := validateMigrationData(data); err != nil {
		t.Fatal(err)
	}
	if string(data.files["routes.json"]) != string(input) {
		t.Fatal("registry bytes changed")
	}
}

func TestMigrationCustomTLSOverride(t *testing.T) {
	for _, variable := range []string{"WTREE_CERT_FILE", "WTREE_KEY_FILE"} {
		t.Run(variable, func(t *testing.T) {
			o, s, d := migrationFixture(t)
			t.Setenv(variable, filepath.Join(t.TempDir(), "custom"))
			env := currentMigrationOptions()
			o.cert, o.key = env.cert, env.key
			if err := migrateConfig(context.Background(), o); err == nil || !strings.Contains(err.Error(), variable) {
				t.Fatalf("override: %v", err)
			}
			names, _ := os.ReadDir(s)
			if len(names) != 1 {
				t.Fatalf("source mutated: %v", names)
			}
			if _, err := os.Lstat(d); !os.IsNotExist(err) {
				t.Fatalf("destination exists: %v", err)
			}
		})
	}
}

func TestMigrationMarkerDestinationBound(t *testing.T) {
	o, source, d := migrationFixture(t)
	data, err := readMigrationData(source, false)
	if err != nil {
		t.Fatal(err)
	}
	data.snapshot.Destination = d
	marker, err := json.Marshal(data.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	o.xdg = filepath.Join(o.home, "elsewhere")
	dest := filepath.Join(o.xdg, "wtree")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dest, migrationMarker), marker, 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrationPreflight(o); err == nil {
		t.Fatal("copied marker accepted")
	}
}

func TestMigrationMarkerSourceBound(t *testing.T) {
	o, source, dest := migrationFixture(t)
	data, err := readMigrationData(source, false)
	if err != nil {
		t.Fatal(err)
	}
	data.snapshot.Source = filepath.Join(o.home, "different-source")
	data.snapshot.Destination = dest
	marker, err := json.Marshal(data.snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, migrationMarker), marker, 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrationPreflight(o); err == nil {
		t.Fatal("marker with different source accepted")
	}
}

func TestMigrationCancelledFailsWithoutMutation(t *testing.T) {
	o, source, dest := migrationFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := migrateConfig(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	names, err := os.ReadDir(source)
	if err != nil || len(names) != 1 || names[0].Name() != "routes.json" {
		t.Fatalf("source mutated: %v %v", names, err)
	}
	if _, err := os.Lstat(filepath.Dir(dest)); !os.IsNotExist(err) {
		t.Fatalf("destination parent created: %v", err)
	}
}

func TestMigrationPortProbeNoBind(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"inactive", unix.ECONNREFUSED, false}, {"ambiguous", unix.ETIMEDOUT, true},
		{"active", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dial := func(network, address string) (net.Conn, error) {
				if address != "127.0.0.1:23456" {
					t.Fatalf("address %q", address)
				}
				if tc.err != nil {
					return nil, tc.err
				}
				a, b := net.Pipe()
				b.Close()
				return a, nil
			}
			err := probeMigrationAddress("127.0.0.1:23456", dial)
			if (err != nil) != tc.wantErr {
				t.Fatalf("probe: %v", err)
			}
			if tc.err != nil && tc.wantErr && !errors.Is(err, tc.err) {
				t.Fatalf("lost cause: %v", err)
			}
		})
	}
}
