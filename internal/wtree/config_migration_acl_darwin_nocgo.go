//go:build darwin && !cgo

package wtree

import "errors"

func migrationNoACL(int) error {
	return errors.New("cannot assess filesystem ACLs on darwin without cgo")
}
