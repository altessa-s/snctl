// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package port

import (
	"fmt"
	"strconv"
)

// DefaultJobs is how many files or notebooks a command handles at once when
// --jobs is 0.
const DefaultJobs = 4

// JobsHelp is the help of a --jobs flag: what runs at a time, then what 0
// stands for.
func JobsHelp(what string) string {
	return what + " at a time (0: " + strconv.Itoa(DefaultJobs) + ")"
}

// CheckJobs refuses a negative --jobs before any work starts.
func CheckJobs(n int) error {
	if n < 0 {
		return fmt.Errorf("%w: --jobs must not be negative", ErrArgument)
	}

	return nil
}

// Jobs is n, or DefaultJobs when n is 0 or less.
func Jobs(n int) int {
	if n <= 0 {
		return DefaultJobs
	}

	return n
}
