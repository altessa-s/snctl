// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package pool_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/altessa-s/snctl/internal/app/pool"
)

// TestEachRunsEveryIndexWithinTheLimit pins that Each runs every index once and never more than jobs at a time, with
// the default limit for jobs 0.
func TestEachRunsEveryIndexWithinTheLimit(t *testing.T) {
	t.Parallel()

	for _, jobs := range []int{0, 1, 3} {
		var (
			mu            sync.Mutex
			seen          = map[int]int{}
			running, peak atomic.Int32
		)

		pool.Each(t.Context(), 20, jobs, func(i int) {
			now := running.Add(1)

			for {
				p := peak.Load()
				if now <= p || peak.CompareAndSwap(p, now) {
					break
				}
			}

			mu.Lock()
			seen[i]++
			mu.Unlock()
			running.Add(-1)
		})

		limit := int32(jobs)
		if jobs == 0 {
			limit = 4
		}

		if len(seen) != 20 || peak.Load() > limit {
			t.Fatalf("jobs %d: %d indexes, peak %d", jobs, len(seen), peak.Load())
		}

		for i, n := range seen {
			if n != 1 {
				t.Fatalf("jobs %d: index %d ran %d times", jobs, i, n)
			}
		}
	}
}

// TestEachStopsClaimingAfterCancel pins that once ctx ends Each hands out no further index and returns.
func TestEachStopsClaimingAfterCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())

	var ran atomic.Int32

	pool.Each(ctx, 100, 1, func(int) {
		if ran.Add(1) == 3 {
			cancel()
		}
	})

	if got := ran.Load(); got != 3 {
		t.Fatalf("ran %d indexes after cancelling at the third", got)
	}
}
