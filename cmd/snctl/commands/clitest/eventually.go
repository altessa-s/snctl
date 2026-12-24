// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package clitest

import (
	"testing"
	"time"
)

// eventuallyPoll is how often Eventually asks its condition again.
const eventuallyPoll = 10 * time.Millisecond

// Eventually asks cond every few milliseconds until it holds or d has
// passed, and reports whether it held. It does not fail t itself, so the
// caller says what never happened; it stops early when t's context ends.
func Eventually(t testing.TB, d time.Duration, cond func() bool) bool {
	t.Helper()

	deadline := time.NewTimer(d)
	defer deadline.Stop()

	tick := time.NewTicker(eventuallyPoll)
	defer tick.Stop()

	for {
		if cond() {
			return true
		}

		select {
		case <-deadline.C:
			return cond()
		case <-t.Context().Done():
			return false
		case <-tick.C:
		}
	}
}
