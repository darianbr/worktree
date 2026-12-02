//go:build linux || darwin

package wtree

import (
	"context"
	"fmt"

	"golang.org/x/sys/unix"
)

// legacyMigrationSource pins the legacy directory and its existing lifecycle
// lock inodes until publication finishes. Locks are never unlinked.
type legacyMigrationSource struct {
	path  string
	root  int
	locks []int
}

var legacyMigrationLockNames = []string{"relay.lock", "relay-start.lock", "routes.json.lock"}

func lockLegacyMigrationSource(ctx context.Context, path string) (*legacyMigrationSource, error) {
	root, _, err := openSafeMigrationHome(path)
	if err != nil {
		return nil, fmt.Errorf("open legacy config: %w", err)
	}
	s := &legacyMigrationSource{path: path, root: root}
	if err := migrationNoACLIfDarwin(root); err != nil {
		s.close()
		return nil, fmt.Errorf("legacy config ACL safety: %w", err)
	}
	for _, name := range legacyMigrationLockNames {
		if err := ctx.Err(); err != nil {
			s.close()
			return nil, err
		}
		fd, err := unix.Openat(root, name, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
		if err != nil {
			s.close()
			return nil, fmt.Errorf("open legacy lock %s: %w", name, err)
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			unix.Close(fd)
			s.close()
			return nil, fmt.Errorf("legacy lock %s is not a regular file", name)
		}
		if err := migrationNoACLIfDarwin(fd); err != nil {
			unix.Close(fd)
			s.close()
			return nil, fmt.Errorf("legacy lock %s ACL safety: %w", name, err)
		}
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
			unix.Close(fd)
			s.close()
			return nil, fmt.Errorf("legacy lock %s is held; stop all old binaries and helpers: %w", name, err)
		}
		s.locks = append(s.locks, fd)
	}
	if err := s.check(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *legacyMigrationSource) close() {
	for i := len(s.locks) - 1; i >= 0; i-- {
		_ = unix.Flock(s.locks[i], unix.LOCK_UN)
		_ = unix.Close(s.locks[i])
	}
	_ = unix.Close(s.root)
}

func (s *legacyMigrationSource) check() error {
	var held, named unix.Stat_t
	if err := unix.Fstat(s.root, &held); err != nil {
		return err
	}
	if err := unix.Lstat(s.path, &named); err != nil {
		return fmt.Errorf("legacy config path changed: %w", err)
	}
	if held.Dev != named.Dev || held.Ino != named.Ino || named.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("legacy config %s was replaced during migration", s.path)
	}
	for i, name := range legacyMigrationLockNames {
		if err := unix.Fstat(s.locks[i], &held); err != nil {
			return err
		}
		if err := unix.Fstatat(s.root, name, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("legacy lock %s changed: %w", name, err)
		}
		if held.Dev != named.Dev || held.Ino != named.Ino || named.Mode&unix.S_IFMT != unix.S_IFREG {
			return fmt.Errorf("legacy lock %s was replaced during migration", name)
		}
	}
	return nil
}

func (s *legacyMigrationSource) snapshot() (*migrationData, error) {
	return readMigrationDataAt(s.root, s.path, true)
}
