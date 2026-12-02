//go:build linux || darwin

package wtree

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// Only filesystems with known Linux POSIX ACL semantics are supported here.
// Darwin ACLs cannot be assessed through these portable descriptor APIs, and
// unknown or remote filesystem ACL semantics are not assumed to be mode bits.
func migrationPublishNoACL(fd int) error {
	if runtime.GOOS != "linux" {
		return errors.New("cannot assess filesystem ACLs on this platform")
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return fmt.Errorf("assess filesystem: %w", err)
	}
	switch uint64(fs.Type) {
	case 0xef53, 0x58465342, 0x9123683e, 0x01021994, 0x794c7630: // ext, xfs, btrfs, tmpfs, overlay
	default:
		return fmt.Errorf("cannot assess ACLs on filesystem type %#x", fs.Type)
	}
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err := unix.Fgetxattr(fd, name, nil)
		if err == nil {
			return fmt.Errorf("ACL %s is present", name)
		}
		if !errors.Is(err, unix.ENODATA) {
			return fmt.Errorf("cannot assess ACL %s: %w", name, err)
		}
	}
	return nil
}

func migrationPublishAncestor(fd int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	uid := uint32(os.Geteuid())
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || (st.Uid != 0 && st.Uid != uid) {
		return errors.New("destination ancestor has untrusted owner or type")
	}
	if st.Mode&0022 != 0 && !(st.Uid == 0 && st.Mode&unix.S_ISVTX != 0) {
		return errors.New("destination ancestor is writable by other users")
	}
	return migrationPublishNoACL(fd)
}

func migrationPublishPrivate(fd int, kind uint32) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Uid != uint32(os.Geteuid()) || uint32(st.Mode)&unix.S_IFMT != kind || st.Mode&0077 != 0 {
		return errors.New("stage object is not private and user-owned")
	}
	return migrationPublishNoACL(fd)
}

type migrationPublishNode struct {
	fd     int
	parent int
	name   string
	stat   unix.Stat_t
	digest [sha256.Size]byte
}

func migrationPublishNodeAt(parent int, name string) (migrationPublishNode, error) {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return migrationPublishNode{}, err
	}
	node := migrationPublishNode{fd: fd, parent: parent, name: name}
	if err := unix.Fstat(fd, &node.stat); err != nil {
		unix.Close(fd)
		return migrationPublishNode{}, err
	}
	return node, nil
}

func migrationPublishMatch(node migrationPublishNode) error {
	var current unix.Stat_t
	if err := unix.Fstatat(node.parent, node.name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if current.Dev != node.stat.Dev || current.Ino != node.stat.Ino || current.Mode&unix.S_IFMT != node.stat.Mode&unix.S_IFMT {
		return fmt.Errorf("entry %q was replaced", node.name)
	}
	return nil
}

// Validate the complete graph, not just paths consumed during writing. In particular,
// no unlisted map entry may be smuggled past the snapshot.
func validatePublishMigration(dest string, data *migrationData, beforePublish func() error) error {
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || dest == "/" || strings.IndexByte(dest, 0) >= 0 {
		return errors.New("destination must be a clean absolute non-root path")
	}
	if data == nil || beforePublish == nil {
		return errors.New("migration data and before-publish check are required")
	}
	s := data.snapshot
	if s.Version != 1 || s.Source == "" || s.Destination != dest || s.Entries == nil {
		return errors.New("invalid migration snapshot")
	}
	allowed := map[string]bool{"routes.json": true, "Caddyfile": true, "port-threshold": true, "tls/ca.pem": true, "tls/ca.key": true, "tls/fullchain.pem": true, "tls/privkey.pem": true, "tls/ca.trusted-hint-shown": true}
	seen := make(map[string]bool)
	for _, e := range s.Entries {
		if seen[e.Path] || e.Mode & ^uint32(0777) != 0 {
			return fmt.Errorf("invalid or duplicate migration entry %q", e.Path)
		}
		seen[e.Path] = true
		if e.Directory {
			if e.Path != "tls" || e.SHA256 != "" {
				return fmt.Errorf("invalid migration directory %q", e.Path)
			}
			if _, ok := data.files[e.Path]; ok {
				return fmt.Errorf("directory %q has file content", e.Path)
			}
			continue
		}
		if !allowed[e.Path] {
			return fmt.Errorf("invalid migration file %q", e.Path)
		}
		b, ok := data.files[e.Path]
		if !ok {
			return fmt.Errorf("missing migration content %q", e.Path)
		}
		sum := sha256.Sum256(b)
		if e.SHA256 != hex.EncodeToString(sum[:]) {
			return fmt.Errorf("migration content hash mismatch for %q", e.Path)
		}
	}
	for name := range data.files {
		if !allowed[name] || !seen[name] {
			return fmt.Errorf("unexpected migration content %q", name)
		}
	}
	for name := range data.files {
		if strings.HasPrefix(name, "tls/") && !seen["tls"] {
			return errors.New("missing tls directory entry")
		}
	}
	return nil
}

func migrationPublishWrite(parent int, name string, b []byte, mode uint32) (migrationPublishNode, error) {
	fd, err := unix.Openat(parent, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return migrationPublishNode{}, err
	}
	node := migrationPublishNode{fd: fd, parent: parent, name: name, digest: sha256.Sum256(b)}
	fail := func(err error) (migrationPublishNode, error) { unix.Close(fd); return migrationPublishNode{}, err }
	if err := migrationPublishPrivate(fd, unix.S_IFREG); err != nil {
		return fail(err)
	}
	for len(b) > 0 {
		n, err := unix.Write(fd, b)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return fail(err)
		}
		if n == 0 {
			return fail(io.ErrShortWrite)
		}
		b = b[n:]
	}
	if err := unix.Fchmod(fd, mode); err != nil {
		return fail(err)
	}
	if err := unix.Fsync(fd); err != nil {
		return fail(err)
	}
	if err := unix.Fstat(fd, &node.stat); err != nil {
		return fail(err)
	}
	return node, nil
}

// Check held files and directory memberships after the callback. These checks do
// not close the check/rename race against a process able to mutate the stage.
func migrationPublishCheckContents(nodes []migrationPublishNode, stageFD, tlsFD int) error {
	for _, fd := range []int{stageFD, tlsFD} {
		if fd == -1 {
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if uint32(st.Mode)&07777 != 0700 {
			return errors.New("stage directory mode changed")
		}
		if err := migrationPublishPrivate(fd, unix.S_IFDIR); err != nil {
			return err
		}
		if _, err := unix.Seek(fd, 0, io.SeekStart); err != nil {
			return err
		}
		dup, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(dup), "migration directory")
		names, readErr := f.Readdirnames(-1)
		closeErr := f.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		want := map[string]bool{}
		for _, n := range nodes {
			if n.parent == fd {
				want[n.name] = true
			}
		}
		for _, name := range names {
			if !want[name] {
				return fmt.Errorf("unexpected stage entry %q", name)
			}
			delete(want, name)
		}
		if len(want) != 0 {
			return fmt.Errorf("stage entries missing in fd %d: %v; found %v", fd, want, names)
		}
	}
	for _, node := range nodes {
		if node.stat.Mode&unix.S_IFMT != unix.S_IFREG {
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstat(node.fd, &st); err != nil {
			return err
		}
		if st.Uid != uint32(os.Geteuid()) || st.Mode != node.stat.Mode || st.Size != node.stat.Size {
			return fmt.Errorf("stage file %q metadata changed", node.name)
		}
		if err := migrationPublishNoACL(node.fd); err != nil {
			return err
		}
		h := sha256.New()
		var offset int64
		buf := make([]byte, 32768)
		for {
			n, err := unix.Pread(node.fd, buf, offset)
			if err == unix.EINTR {
				continue
			}
			if err != nil {
				return err
			}
			if n == 0 {
				break
			}
			_, _ = h.Write(buf[:n])
			offset += int64(n)
		}
		if !bytes.Equal(h.Sum(nil), node.digest[:]) {
			return fmt.Errorf("stage file %q contents changed", node.name)
		}
	}
	return nil
}

// publishMigration is not wired into migrateConfig. It trusts root and other
// processes with the effective UID, and excludes other users only when every
// ancestor, stage object, and filesystem passes the owner, mode and ACL checks.
// A root-owned sticky ancestor protects trusted-owned entries, including the
// user-owned stage. Inode checks cannot defeat a same-UID or privileged actor
// racing the final rename. Unsupported ACL semantics fail closed; this helper
// must not be enabled without reviewing those platform and filesystem limits.
// On failure a private stage may remain for manual inspection.
func publishMigration(dest string, data *migrationData, beforePublish func() error) (resultErr error) {
	if err := validatePublishMigration(dest, data, beforePublish); err != nil {
		return err
	}
	root, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open filesystem root: %w", err)
	}
	defer unix.Close(root)
	if err := migrationPublishAncestor(root); err != nil {
		return fmt.Errorf("unsafe filesystem root: %w", err)
	}
	nodes := []migrationPublishNode{}
	ancestorFDs := []int{root}
	defer func() {
		for i := len(nodes) - 1; i >= 0; i-- {
			unix.Close(nodes[i].fd)
		}
	}()
	parent := root
	components := strings.Split(strings.TrimPrefix(dest, "/"), "/")
	for _, component := range components[:len(components)-1] {
		node, e := migrationPublishNodeAt(parent, component)
		if errors.Is(e, unix.ENOENT) {
			e = unix.Mkdirat(parent, component, 0700)
			if e != nil && !errors.Is(e, unix.EEXIST) {
				return fmt.Errorf("create destination ancestor %q: %w", component, e)
			}
			node, e = migrationPublishNodeAt(parent, component)
			if e == nil {
				if syncErr := unix.Fsync(parent); syncErr != nil {
					unix.Close(node.fd)
					return fmt.Errorf("sync destination ancestor parent: %w", syncErr)
				}
			}
		}
		if e != nil {
			return fmt.Errorf("open destination ancestor %q: %w", component, e)
		}
		nodes = append(nodes, node)
		if err := migrationPublishAncestor(node.fd); err != nil {
			return fmt.Errorf("unsafe destination ancestor %q: %w", component, err)
		}
		ancestorFDs = append(ancestorFDs, node.fd)
		parent = node.fd
	}
	var stageName string
	var stage migrationPublishNode
	stageFound := false
	published := false
	defer func() {
		if resultErr != nil && stageFound && !published {
			resultErr = fmt.Errorf("%w; private migration stage may remain and requires manual inspection", resultErr)
		}
	}()
	for i := 0; i < 16; i++ {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return fmt.Errorf("generate stage name: %w", err)
		}
		stageName = ".wtree-migration-" + hex.EncodeToString(random[:])
		err = unix.Mkdirat(parent, stageName, 0700)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return fmt.Errorf("create migration stage: %w", err)
		}
		stageFound = true
		stage, err = migrationPublishNodeAt(parent, stageName)
		if err != nil {
			return fmt.Errorf("open migration stage: %w", err)
		}
		nodes = append(nodes, stage)
		break
	}
	if !stageFound {
		return errors.New("could not allocate migration stage")
	}
	if err := migrationPublishPrivate(stage.fd, unix.S_IFDIR); err != nil {
		return fmt.Errorf("unsafe migration stage: %w", err)
	}
	if err := unix.Fchmod(stage.fd, 0700); err != nil {
		return fmt.Errorf("set stage mode: %w", err)
	}
	tlsFD := -1
	var tlsMode uint32
	for _, entry := range data.snapshot.Entries {
		if !entry.Directory {
			continue
		}
		if err := unix.Mkdirat(stage.fd, "tls", 0700); err != nil {
			return fmt.Errorf("create tls directory: %w", err)
		}
		node, err := migrationPublishNodeAt(stage.fd, "tls")
		if err != nil {
			return fmt.Errorf("open tls directory: %w", err)
		}
		nodes = append(nodes, node)
		if err := migrationPublishPrivate(node.fd, unix.S_IFDIR); err != nil {
			return fmt.Errorf("unsafe tls stage: %w", err)
		}
		if err := unix.Fchmod(node.fd, 0700); err != nil {
			return fmt.Errorf("set private tls mode: %w", err)
		}
		tlsFD = node.fd
		tlsMode = entry.Mode
	}
	for _, entry := range data.snapshot.Entries {
		if entry.Directory {
			continue
		}
		fileParent, name := stage.fd, entry.Path
		if strings.HasPrefix(name, "tls/") {
			fileParent, name = tlsFD, strings.TrimPrefix(name, "tls/")
		}
		node, err := migrationPublishWrite(fileParent, name, data.files[entry.Path], entry.Mode)
		if err != nil {
			return fmt.Errorf("write migration file %q: %w", entry.Path, err)
		}
		nodes = append(nodes, node)
	}
	marker, err := json.Marshal(data.snapshot)
	if err != nil {
		return fmt.Errorf("marshal migration marker: %w", err)
	}
	node, err := migrationPublishWrite(stage.fd, migrationMarker, marker, 0600)
	if err != nil {
		return fmt.Errorf("write migration marker: %w", err)
	}
	nodes = append(nodes, node)
	if tlsFD != -1 {
		if err := unix.Fsync(tlsFD); err != nil {
			return fmt.Errorf("sync tls directory: %w", err)
		}
	}
	if err := unix.Fsync(stage.fd); err != nil {
		return fmt.Errorf("sync migration stage: %w", err)
	}
	if err := beforePublish(); err != nil {
		return fmt.Errorf("before migration publication: %w", err)
	}
	if err := migrationPublishCheckContents(nodes, stage.fd, tlsFD); err != nil {
		return fmt.Errorf("recheck migration stage: %w", err)
	}
	for _, fd := range ancestorFDs {
		if err := migrationPublishAncestor(fd); err != nil {
			return fmt.Errorf("recheck destination ancestor: %w", err)
		}
	}
	for _, node := range nodes {
		if err := migrationPublishMatch(node); err != nil {
			return fmt.Errorf("recheck migration path: %w", err)
		}
	}
	// The enclosing stage remains 0700, even when the preserved TLS mode is open.
	if tlsFD != -1 {
		if err := unix.Fchmod(tlsFD, tlsMode); err != nil {
			return fmt.Errorf("set tls directory mode: %w", err)
		}
		if err := unix.Fsync(tlsFD); err != nil {
			return fmt.Errorf("sync tls directory: %w", err)
		}
	}
	if err := renameNoReplaceAt(parent, stageName, parent, components[len(components)-1]); err != nil {
		return fmt.Errorf("publish migration: %w", err)
	}
	published = true
	if err := unix.Fsync(parent); err != nil {
		return fmt.Errorf("migration published at %s, but syncing its parent failed: %w", dest, err)
	}
	return nil
}
