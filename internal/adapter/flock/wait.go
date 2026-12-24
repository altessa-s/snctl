// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package flock

import (
	"context"
	"os"
	"time"
)

// Wait takes the lock on f, trying again every poll while another holder
// has it, until it gets the lock or ctx ends. A free lock is taken even when
// ctx has already ended; a lock that stays busy returns ctx.Err(), and a
// failure to lock at all returns that failure at once.
func Wait(ctx context.Context, f *os.File, poll time.Duration) error {
	for {
		busy, err := TryLock(f)
		if err != nil || !busy {
			return err
		}

		timer := time.NewTimer(poll)

		select {
		case <-ctx.Done():
			timer.Stop()

			return ctx.Err()
		case <-timer.C:
		}
	}
}
