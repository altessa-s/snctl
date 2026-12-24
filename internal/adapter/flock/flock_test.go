// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package flock_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/adapter/flock"
)

// A lock taken through one open file is busy through another until it is
// let go.
func TestTryLock(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ".lock")
	open := func() *os.File {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = f.Close() })

		return f
	}

	first, second := open(), open()
	if busy, err := flock.TryLock(first); busy || err != nil {
		t.Fatal(busy, err)
	}
	if busy, err := flock.TryLock(second); !busy || err != nil {
		t.Fatal(busy, err)
	}
	if err := flock.Unlock(first); err != nil {
		t.Fatal(err)
	}

	if busy, err := flock.TryLock(second); busy || err != nil {
		t.Fatal(busy, err)
	}

	_ = first.Close()
	if _, err := flock.TryLock(first); err == nil {
		t.Fatal("a closed file was locked")
	}
}

// TestWait pins that Wait takes a free lock at once, keeps polling a busy
// one until its holder lets go, gives up with the context's error when the
// context ends first, and reports a file it cannot lock.
func TestWait(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), ".lock")
	open := func() *os.File {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = f.Close() })

		return f
	}

	holder, waiter := open(), open()
	if err := flock.Wait(t.Context(), holder, time.Millisecond); err != nil {
		t.Fatal(err)
	}

	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()

	if err := flock.Wait(short, waiter, time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a busy lock = %v, want the deadline", err)
	}

	released := make(chan error, 1)

	go func() {
		time.Sleep(20 * time.Millisecond)

		released <- flock.Unlock(holder)
	}()

	if err := flock.Wait(t.Context(), waiter, time.Millisecond); err != nil {
		t.Fatal(err)
	}

	if err := <-released; err != nil {
		t.Fatal(err)
	}

	_ = holder.Close()
	if err := flock.Wait(t.Context(), holder, time.Millisecond); err == nil {
		t.Fatal("a closed file was locked")
	}
}
