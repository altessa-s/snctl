// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package localfs

import "golang.org/x/sys/unix"

// renameExclusive renames from to to in the directory fd with renameatx_np and RENAME_EXCL, so it fails if to exists.
func renameExclusive(fd int, from, to string) error {
	return unix.RenameatxNp(fd, from, fd, to, unix.RENAME_EXCL)
}
