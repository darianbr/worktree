//go:build linux

package wtree

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// Only filesystems with known Linux POSIX ACL semantics are supported here.
// Unknown or remote filesystem ACL semantics are not assumed to be mode bits.
func migrationNoACL(fd int) error {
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
