package wtree

import "golang.org/x/sys/unix"

func renameNoReplaceAt(sourceDir int, source string, destDir int, dest string) error {
	return unix.RenameatxNp(sourceDir, source, destDir, dest, unix.RENAME_EXCL)
}
