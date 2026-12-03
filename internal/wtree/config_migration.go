//go:build linux || darwin

package wtree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const migrationMarker = ".migration-snapshot.json"

type migrationOptions struct {
	goos, home, xdg, override, cert, key string
	probe                                func() error
	requireMigrationACL                  bool
}
type migrationEntry struct {
	Path      string `json:"path"`
	Mode      uint32 `json:"mode"`
	SHA256    string `json:"sha256,omitempty"`
	Directory bool   `json:"directory,omitempty"`
}
type migrationSnapshot struct {
	Version     int              `json:"version"`
	Source      string           `json:"source"`
	Destination string           `json:"destination"`
	Entries     []migrationEntry `json:"entries"`
}
type migrationData struct {
	snapshot migrationSnapshot
	files    map[string][]byte
}

func currentMigrationOptions() migrationOptions {
	return migrationOptions{goos: runtime.GOOS, home: os.Getenv("HOME"), xdg: os.Getenv("XDG_CONFIG_HOME"), override: os.Getenv("WTREE_CONFIG_DIR"), cert: os.Getenv("WTREE_CERT_FILE"), key: os.Getenv("WTREE_KEY_FILE")}
}
func migrationPaths(o migrationOptions) (string, string, error) {
	s, err := legacyDarwinConfigDir(o.home)
	if err != nil {
		return "", "", err
	}
	p, err := resolvePaths(o.goos, o.home, o.xdg, "", "", "", "")
	if err != nil {
		return "", "", err
	}
	s, err = filepath.Abs(s)
	if err != nil {
		return "", "", err
	}
	d, err := filepath.Abs(p.Dir)
	return s, d, err
}

// MigrateConfig copies the old macOS default into a new, previously absent XDG directory.
// All older binaries and helpers must first be stopped: v0.2 helpers are unguarded.
func MigrateConfig(ctx context.Context) error { return migrateConfig(ctx, currentMigrationOptions()) }

func migrationPreflight(o migrationOptions) error {
	if o.goos != "darwin" || o.override != "" {
		return nil
	}
	s, d, err := migrationPaths(o)
	if err != nil {
		return err
	}
	data, err := readMigrationData(s, false)
	if err != nil {
		return fmt.Errorf("inspect legacy config %s: %w", s, err)
	}
	marker, err := readMigrationMarker(d)
	if err != nil {
		return fmt.Errorf("inspect migration marker in %s: %w", d, err)
	}
	if marker != nil {
		if data != nil {
			data.snapshot.Destination = d
		}
		if data == nil || !reflect.DeepEqual(*marker, data.snapshot) {
			return fmt.Errorf("legacy config %s changed since migration to %s; stop all old binaries and reconcile manually", s, d)
		}
		return nil
	}
	if data == nil || len(data.snapshot.Entries) == 0 {
		return nil
	}
	return fmt.Errorf("legacy config exists at %s; destination is %s. Stop all old wtree binaries and helpers (v0.2 helpers are unguarded), then run 'wtree migrate-config'; resolve any existing destination manually (no merge)", s, d)
}

func readMigrationMarker(dest string) (*migrationSnapshot, error) {
	root, err := unix.Open(dest, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(root)
	b, mode, err := readRegularAt(root, migrationMarker)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if mode != 0600 {
		return nil, errors.New("migration marker must be private (0600)")
	}
	var m migrationSnapshot
	if err = json.Unmarshal(b, &m); err != nil || m.Version != 1 || m.Source == "" || m.Destination != dest || m.Entries == nil {
		return nil, errors.New("invalid or incomplete migration marker; reconcile manually")
	}
	return &m, nil
}

func readRegularAt(dir int, name string) ([]byte, uint32, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	if err = migrationNoACLIfDarwin(fd); err != nil {
		unix.Close(fd)
		return nil, 0, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", name)
	}
	b, err := io.ReadAll(f)
	return b, uint32(st.Mode().Perm()), err
}
func readMigrationData(source string, runtimeCheck bool) (*migrationData, error) {
	fd, _, err := openSafeMigrationHome(source)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	return readMigrationDataAt(fd, source, runtimeCheck)
}

// Open a fresh file description for each scan so Readdirnames does not share
// an offset with the pinned directory or a previous scan.
func readMigrationDataAt(sourceFD int, source string, runtimeCheck bool) (*migrationData, error) {
	fd, err := unix.Openat(sourceFD, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	root := os.NewFile(uintptr(fd), source)
	defer root.Close()
	data := &migrationData{snapshot: migrationSnapshot{Version: 1, Source: source, Entries: []migrationEntry{}}, files: map[string][]byte{}}
	var walk func(*os.File, string) error
	walk = func(dir *os.File, prefix string) error {
		names, err := dir.Readdirnames(-1)
		if err != nil {
			return err
		}
		sort.Strings(names)
		for _, name := range names {
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			if prefix == "" && (name == "relay.lock" || name == "relay-start.lock" || name == "routes.json.lock") {
				_, _, err := readRegularAt(int(dir.Fd()), name)
				if err != nil {
					return fmt.Errorf("invalid runtime lock %s: %w", rel, err)
				}
				continue
			}
			if prefix == "" && (name == "relay.sock" || name == "relay-start.ticket") {
				if runtimeCheck {
					return fmt.Errorf("legacy %s exists; stop all old binaries and helpers and resolve it manually", name)
				}
				continue
			}
			if rel == "tls" {
				childfd, e := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
				if e != nil {
					return fmt.Errorf("invalid tls directory: %w", e)
				}
				child := os.NewFile(uintptr(childfd), rel)
				st, e := child.Stat()
				if e == nil {
					data.snapshot.Entries = append(data.snapshot.Entries, migrationEntry{Path: rel, Mode: uint32(st.Mode().Perm()), Directory: true})
					e = walk(child, rel)
				}
				child.Close()
				if e != nil {
					return e
				}
				continue
			}
			switch rel {
			case "routes.json", "Caddyfile", "port-threshold", "tls/ca.pem", "tls/ca.key", "tls/fullchain.pem", "tls/privkey.pem", "tls/ca.trusted-hint-shown":
			default:
				return fmt.Errorf("unexpected legacy entry %s; resolve manually", rel)
			}
			b, mode, e := readRegularAt(int(dir.Fd()), name)
			if e != nil {
				return fmt.Errorf("read %s: %w", rel, e)
			}
			sum := sha256.Sum256(b)
			data.snapshot.Entries = append(data.snapshot.Entries, migrationEntry{Path: rel, Mode: mode, SHA256: hex.EncodeToString(sum[:])})
			data.files[rel] = b
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return nil, err
	}
	return data, nil
}

// Reject duplicate object members, including spellings json.Unmarshal would
// match case-insensitively. Otherwise different readers can see different data.
func rejectDuplicateJSONKeys(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	var value func() error
	value = func() error {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return errors.New("invalid object key")
				}
				name = strings.ToLower(name)
				if seen[name] {
					return fmt.Errorf("duplicate field %q", name)
				}
				seen[name] = true
				if err := value(); err != nil {
					return err
				}
			}
		case '[':
			for dec.More() {
				if err := value(); err != nil {
					return err
				}
			}
		default:
			return errors.New("unexpected JSON delimiter")
		}
		_, err = dec.Token()
		return err
	}
	if err := value(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func validateMigrationData(d *migrationData) error {
	if b, ok := d.files["routes.json"]; ok {
		var r registryFile
		if err := rejectDuplicateJSONKeys(b); err != nil {
			return fmt.Errorf("legacy routes.json is invalid: %w", err)
		}
		decoder := json.NewDecoder(bytes.NewReader(b))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&r) != nil || r.Version != 1 || r.Routes == nil {
			return errors.New("legacy routes.json is invalid or unsupported")
		}
		seen := map[string]bool{}
		for _, route := range r.Routes {
			if len(route.Slug) == 0 || len(route.Slug) > 63 || !validLabel.MatchString(route.Slug) || seen[route.Slug] || route.Port == 0 || !filepath.IsAbs(route.Worktree) {
				return fmt.Errorf("legacy routes.json has invalid or duplicate route %q", route.Slug)
			}
			seen[route.Slug] = true
		}
	}
	for _, pair := range [][2]string{{"tls/ca.pem", "tls/ca.key"}, {"tls/fullchain.pem", "tls/privkey.pem"}} {
		cert, c := d.files[pair[0]]
		key, k := d.files[pair[1]]
		if c != k {
			return fmt.Errorf("incomplete TLS pair %s and %s", pair[0], pair[1])
		}
		if !c {
			continue
		}
		p, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return fmt.Errorf("invalid TLS pair %s: %w", pair[0], err)
		}
		if pair[0] == "tls/ca.pem" {
			parsed, err := x509.ParseCertificate(p.Certificate[0])
			if err != nil || !parsed.IsCA {
				return errors.New("invalid legacy CA certificate")
			}
		}
	}
	return nil
}

func probeMigrationPort() error {
	return probeMigrationAddress("127.0.0.1:443", func(network, address string) (net.Conn, error) {
		return net.DialTimeout(network, address, time.Second)
	})
}
func probeMigrationAddress(address string, dial func(string, string) (net.Conn, error)) error {
	conn, err := dial("tcp4", address)
	if err == nil {
		conn.Close()
		return fmt.Errorf("listener at %s; stop old helpers and resolve it manually", address)
	}
	if errors.Is(err, unix.ECONNREFUSED) {
		return nil
	}
	return fmt.Errorf("cannot determine whether %s is active; stop old helpers and resolve manually: %w", address, err)
}

func migrateConfig(ctx context.Context, o migrationOptions) error {
	if o.cert != "" {
		return errors.New("migrate-config refuses WTREE_CERT_FILE; unset it first")
	}
	if o.key != "" {
		return errors.New("migrate-config refuses WTREE_KEY_FILE; unset it first")
	}
	if o.override != "" {
		return errors.New("migrate-config refuses WTREE_CONFIG_DIR; unset it first")
	}
	if o.goos != "darwin" {
		return errors.New("migrate-config is only available on macOS")
	}
	o.requireMigrationACL = true
	lockCtx, cancel := context.WithTimeout(ctx, LockTimeout())
	defer cancel()
	release, err := acquireConfigMigrationLock(lockCtx, o)
	if err != nil {
		return fmt.Errorf("lock configuration migration: %w", err)
	}
	defer release()
	source, dest, err := migrationPaths(o)
	if err != nil {
		return err
	}
	canonicalSource, err := canonicalMigrationPath(source)
	if err != nil {
		return err
	}
	canonicalDest, err := canonicalMigrationPath(dest)
	if err != nil {
		return err
	}
	if migrationPathsOverlap(canonicalSource, canonicalDest) || migrationPathsOverlap(canonicalDest, canonicalSource) {
		return errors.New("legacy and destination paths overlap or alias")
	}
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("destination %s already exists; resolve manually without merging", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	initial, err := readMigrationData(source, true)
	if err != nil {
		return err
	}
	if initial == nil || len(initial.snapshot.Entries) == 0 {
		return errors.New("no persistent legacy configuration to migrate")
	}
	if err := validateMigrationData(initial); err != nil {
		return err
	}
	legacy, err := lockLegacyMigrationSource(ctx, source)
	if err != nil {
		return err
	}
	defer legacy.close()
	data, err := legacy.snapshot()
	if err != nil {
		return err
	}
	if len(data.snapshot.Entries) == 0 {
		return errors.New("no persistent legacy configuration to migrate")
	}
	if err := validateMigrationData(data); err != nil {
		return err
	}
	data.snapshot.Destination = dest
	probe := o.probe
	if probe == nil {
		probe = probeMigrationPort
	}
	if err := probe(); err != nil {
		return err
	}
	return publishMigration(dest, data, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := legacy.check(); err != nil {
			return err
		}
		again, err := legacy.snapshot()
		if err != nil {
			return err
		}
		again.snapshot.Destination = dest
		if !reflect.DeepEqual(data.snapshot, again.snapshot) {
			return errors.New("legacy state changed during migration; stop all old binaries and retry")
		}
		return nil
	})
}

func migrationPathsOverlap(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}
