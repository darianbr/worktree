//go:build linux || darwin

package wtree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const configMigrationLockName = ".wtree-migration.lock"

// acquireConfigMigrationLock serializes modern macOS default bootstrap and
// migration. The lock is permanent and outside both configuration trees.
// Same-UID processes are trusted: advisory locking and pathname validation do
// not protect against a malicious process running as the same user.
func acquireConfigMigrationLock(ctx context.Context, o migrationOptions) (func(), error) {
	if o.goos != "darwin" || o.override != "" {
		return func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o.home == "" || !filepath.IsAbs(o.home) {
		return nil, errors.New("migration lock requires an absolute HOME")
	}
	dir, home, err := openSafeMigrationHome(o.home)
	if err != nil {
		return nil, fmt.Errorf("migration lock home: %w", err)
	}
	defer unix.Close(dir)
	source, dest, err := migrationPaths(o)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(home, configMigrationLockName)
	for _, tree := range []string{source, dest} {
		canonical, err := canonicalMigrationPath(tree)
		if err != nil {
			return nil, fmt.Errorf("resolve config path for migration lock: %w", err)
		}
		rel, err := filepath.Rel(canonical, lockPath)
		if err != nil {
			return nil, err
		}
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return nil, fmt.Errorf("migration lock %s would be inside config tree %s", lockPath, tree)
		}
	}
	fd, err := unix.Openat(dir, configMigrationLockName, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("open migration lock: %w", err)
	}
	locked := false
	defer func() {
		if !locked {
			unix.Close(fd)
		}
	}()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if err := validateMigrationLockStat(&st); err != nil {
		return nil, err
	}
	if err := migrationNoACLIfDarwin(fd); err != nil {
		return nil, fmt.Errorf("migration lock ACL safety: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			return nil, fmt.Errorf("lock migration lock: %w", err)
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	var held, named unix.Stat_t
	if err := unix.Fstat(fd, &held); err != nil {
		return nil, err
	}
	if err := unix.Fstatat(dir, configMigrationLockName, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return nil, fmt.Errorf("verify migration lock name: %w", err)
	}
	if err := validateMigrationLockStat(&held); err != nil {
		return nil, err
	}
	if err := validateMigrationLockStat(&named); err != nil {
		return nil, err
	}
	if held.Dev != named.Dev || held.Ino != named.Ino {
		return nil, errors.New("migration lock was replaced while waiting")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	locked = true
	var once sync.Once
	return func() { once.Do(func() { _ = unix.Flock(fd, unix.LOCK_UN); _ = unix.Close(fd) }) }, nil
}

func validateMigrationLockStat(st *unix.Stat_t) error {
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
		return errors.New("migration lock must be a singly linked, user-owned regular file with mode 0600")
	}
	return nil
}

// Walk from root using no-follow directory descriptors. A symlink may be
// followed only from a protected directory and only if root or the user owns
// the link. Restart at root for its target, validating the resolved ancestry.
// Root-owned sticky directories (such as /tmp) protect their entries from
// other users; same-user tampering is explicitly outside the threat model.
func openSafeMigrationHome(path string) (int, string, error) {
	path = filepath.Clean(path)
	for links := 0; links <= 40; links++ {
		fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if err != nil {
			return -1, "", err
		}
		var root unix.Stat_t
		if err = unix.Fstat(fd, &root); err == nil {
			err = validateMigrationDirectory(&root, "/")
			if err == nil {
				err = migrationNoACLIfDarwin(fd)
			}
		}
		if err != nil {
			unix.Close(fd)
			return -1, "", err
		}
		current := "/"
		components := strings.Split(strings.TrimPrefix(path, "/"), "/")
		restarted := false
		for i, component := range components {
			if component == "" {
				continue
			}
			var st unix.Stat_t
			if err = unix.Fstatat(fd, component, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
				unix.Close(fd)
				return -1, "", err
			}
			if st.Mode&unix.S_IFMT == unix.S_IFLNK {
				if st.Uid != 0 && st.Uid != uint32(os.Geteuid()) {
					unix.Close(fd)
					return -1, "", fmt.Errorf("unsafe symlink owner: %s", filepath.Join(current, component))
				}
				buf := make([]byte, 4096)
				n, e := unix.Readlinkat(fd, component, buf)
				unix.Close(fd)
				if e != nil {
					return -1, "", e
				}
				if n == len(buf) {
					return -1, "", errors.New("migration home symlink target is too long")
				}
				target := string(buf[:n])
				if !filepath.IsAbs(target) {
					target = filepath.Join(current, target)
				}
				parts := append([]string{target}, components[i+1:]...)
				path = filepath.Clean(filepath.Join(parts...))
				restarted = true
				break
			}
			child, e := unix.Openat(fd, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			unix.Close(fd)
			if e != nil {
				return -1, "", e
			}
			fd = child
			current = filepath.Join(current, component)
			if e = unix.Fstat(fd, &st); e == nil {
				e = validateMigrationDirectory(&st, current)
				if e == nil {
					e = migrationNoACLIfDarwin(fd)
				}
			}
			if e != nil {
				unix.Close(fd)
				return -1, "", e
			}
		}
		if !restarted {
			return fd, current, nil
		}
	}
	return -1, "", errors.New("too many symlinks in migration home")
}

func validateMigrationDirectory(st *unix.Stat_t, path string) error {
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
		return fmt.Errorf("unsafe migration lock ancestor %s: untrusted owner or not a directory", path)
	}
	if st.Mode&0022 != 0 && !(st.Uid == 0 && st.Mode&unix.S_ISVTX != 0) {
		return fmt.Errorf("unsafe migration lock ancestor %s: group/world writable", path)
	}
	return nil
}

// Resolve the existing prefix, retaining nonexistent suffixes so that a
// not-yet-created destination can still be checked for containing the lock.
func canonicalMigrationPath(path string) (string, error) {
	path = filepath.Clean(path)
	suffix := []string{}
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return filepath.Join(append([]string{resolved}, suffix...)...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		// An existing dangling symlink is not a nonexistent suffix; treating it
		// as one could hide a configuration tree enclosing the lock.
		if _, statErr := os.Lstat(path); statErr == nil {
			return "", err
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", statErr
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", err
		}
		suffix = append([]string{filepath.Base(path)}, suffix...)
		path = parent
	}
}
