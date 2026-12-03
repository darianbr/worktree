//go:build darwin && cgo

package wtree

/*
#cgo CFLAGS: -D_DARWIN_C_SOURCE
#include <errno.h>
#include <sys/acl.h>

static int wtree_acl_has_entries(int fd, int type, int *out_present, int *out_errno) {
	errno = 0;
	acl_t acl = acl_get_fd_np(fd, type);
	if (acl == NULL) {
		*out_present = 0;
		*out_errno = errno;
		return -1;
	}
	acl_entry_t entry;
	int rc = acl_get_entry(acl, ACL_FIRST_ENTRY, &entry);
	if (rc == -1) {
		*out_present = 0;
		*out_errno = errno;
		acl_free(acl);
		return -1;
	}
	*out_present = (rc == 1) ? 1 : 0;
	*out_errno = 0;
	acl_free(acl);
	return 0;
}
*/
import "C"

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

func migrationNoACL(fd int) error {
	var present C.int
	var errNo C.int
	rc := C.wtree_acl_has_entries(C.int(fd), C.int(C.ACL_TYPE_EXTENDED), &present, &errNo)
	if rc == 0 {
		if present != 0 {
			return errors.New("extended ACL is present")
		}
		return nil
	}
	if errNo == 0 {
		return errors.New("cannot assess filesystem ACLs")
	}
	err := unix.Errno(errNo)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	return fmt.Errorf("cannot assess filesystem ACLs: %w", err)
}
