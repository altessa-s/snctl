//go:build !windows

// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package cache

// openBodyError reports whether err means that a body could not be removed because it is open.
// It is always false here, since Unix can unlink an open file without disturbing its readers.
func openBodyError(error) bool { return false }
