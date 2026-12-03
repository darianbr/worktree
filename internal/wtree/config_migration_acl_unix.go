//go:build linux || darwin

package wtree

import "runtime"

func migrationNoACLIfDarwin(fd int) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return migrationNoACL(fd)
}
