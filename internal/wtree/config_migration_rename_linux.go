package wtree

import "golang.org/x/sys/unix"

func renameNoReplaceAt(sourceDir int, source string, destDir int, dest string) error {
	return unix.Renameat2(sourceDir, source, destDir, dest, unix.RENAME_NOREPLACE)
}
