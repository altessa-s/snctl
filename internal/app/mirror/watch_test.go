// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package mirror

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/port"
	"github.com/altessa-s/snctl/internal/porttest"
)

// eventWatcher is a directory watcher double. It calls ready at once, signals on ready, and calls changed for each
// value sent on events, or returns fail without watching.
type eventWatcher struct {
	events chan struct{}
	ready  chan struct{}
	fail   error
}

// Watch returns w.fail when set. Otherwise it calls ready, signals on the ready channel, and calls changed for each
// event until ctx ends.
func (w *eventWatcher) Watch(ctx context.Context, _ string, _ func(string) bool, ready, changed func()) error {
	if w.fail != nil {
		return w.fail
	}

	ready()

	select {
	case w.ready <- struct{}{}:
	default:
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.events:
			changed()
		}
	}
}

// receive returns the next value from ch, and fails the test when nothing arrives within five seconds.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()

	select {
	case got := <-ch:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("no result")

		var zero T

		return zero
	}
}

// sleepers fails the test unless n goroutines are asleep on the timer tm within five seconds.
func sleepers(t *testing.T, tm *porttest.Timer, n int) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if !tm.WaitSleepers(ctx, n) {
		t.Fatal("timer did not sleep")
	}
}

// TestWatchInjectedDirectoryEvents pins that after the first pass, an event from the directory watcher starts another
// pass once the debounce wait ends, and that this pass uploads a new local file.
func TestWatchInjectedDirectoryEvents(t *testing.T) {
	t.Parallel()
	f := setup(t)
	tm := porttest.NewTimer(now)
	watcher := &eventWatcher{events: make(chan struct{}, 10), ready: make(chan struct{}, 1)}
	f.e.timer, f.e.dirs = tm, watcher

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	passes := make(chan port.MirrorPass, 20)

	done := make(chan error, 1)
	go func() {
		done <- f.e.Watch(ctx, f.spec, port.MirrorRunOptions{Poll: time.Second, Debounce: time.Millisecond, Rescan: time.Hour}, func(p port.MirrorPass) { passes <- p })
	}()

	receive(t, watcher.ready)
	receive(t, passes)
	f.write("new.pdf", "new")

	watcher.events <- struct{}{}

	sleepers(t, tm, 2)
	tm.Wake()

	if p := receive(t, passes); !has(p, port.MirrorUpload) {
		t.Fatal(p)
	}

	cancel()

	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
}

// TestFeedRepeatsAndReconnect pins that a changed-files event from the feed triggers once, that the same event again,
// within repeatWindow, and an event of another type do not, that a "connected" event triggers, and that the same
// changed-files event triggers again once repeatWindow has passed.
func TestFeedRepeatsAndReconnect(t *testing.T) {
	t.Parallel()
	f := setup(t)
	tm := porttest.NewTimer(now)
	f.e.timer = tm

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	triggered := make(chan struct{}, 20)

	done := make(chan struct{})
	go func() { defer close(done); f.e.listen(ctx, func() { triggered <- struct{}{} }) }()

	event := port.Change{Type: "files", ID: "1", Kind: "update"}
	f.c.feed <- event

	receive(t, triggered)

	f.c.feed <- event

	f.c.feed <- port.Change{Type: "tasks", ID: "2"}

	f.c.feed <- port.Change{Type: "connected"}

	receive(t, triggered)

	select {
	case <-triggered:
		t.Fatal("repeat triggered a pass")
	default:
	}

	tm.Jump(repeatWindow)

	f.c.feed <- event

	receive(t, triggered)
	cancel()
	receive(t, done)
}

// TestPollingFallbackRescanAndSleepJump pins that while the watcher is not watching, poll triggers when a file
// appears, and triggers again after the clock jumps by an hour. It also pins that look returns a non-empty signature
// for a missing directory.
func TestPollingFallbackRescanAndSleepJump(t *testing.T) {
	t.Parallel()
	f := setup(t)
	tm := porttest.NewTimer(now)
	f.e.timer = tm

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ch := make(chan struct{}, 10)
	done := make(chan struct{})
	watched := &atomic.Bool{}

	go func() {
		defer close(done)

		f.e.poll(ctx, f.dir, f.e.look(f.dir), time.Second, time.Minute, watched, func() { ch <- struct{}{} })
	}()

	sleepers(t, tm, 1)
	f.write("a.pdf", "a")
	tm.Wake()
	receive(t, ch)
	sleepers(t, tm, 1)
	tm.Jump(time.Hour)
	tm.Wake()
	receive(t, ch)
	cancel()
	receive(t, done)

	if f.e.look(filepath.Join(f.dir, "missing")) == "" {
		t.Fatal("missing directory had no signature")
	}
}

// TestWatchFallbackRetriesAndLock pins that watchDir triggers when the directory watcher fails and again after the
// rescan wait, that it notes the failure once for repeated retries, again for a new reason and again for the same reason
// after the watcher recovered, that the note is a warning with the reason in its detail and no error, and that waitLock
// reports ErrMirrorBusy while another handle holds the directory and takes the lock after it is released.
func TestWatchFallbackRetriesAndLock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	tm := porttest.NewTimer(now)
	f.e.timer = tm
	f.e.dirs = &eventWatcher{fail: errBoom}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	triggered := make(chan struct{}, 5)

	var notes watchNotes

	done := make(chan struct{})
	go func() {
		defer close(done)

		f.e.watchDir(ctx, f.dir, time.Minute, &atomic.Bool{}, &notes, func() { triggered <- struct{}{} })
	}()

	receive(t, triggered)
	sleepers(t, tm, 1)
	tm.Wake()
	receive(t, triggered)
	cancel()
	receive(t, done)

	// Two failures with one message make one warning.
	if note, ok := notes.take(); !ok || note.Kind != port.MirrorWarning || note.Err != nil || !strings.Contains(note.Detail, errBoom.Error()) {
		t.Fatalf("first watcher failure = %+v, %v", note, ok)
	}

	if note, ok := notes.take(); ok {
		t.Fatalf("a repeated failure was reported again: %+v", note)
	}

	notes.failed(errors.New("another reason"))

	if note, ok := notes.take(); !ok || !strings.Contains(note.Detail, "another reason") {
		t.Fatalf("a new reason = %+v, %v", note, ok)
	}

	notes.recovered()
	notes.failed(errors.New("another reason"))

	if note, ok := notes.take(); !ok || !strings.Contains(note.Detail, "another reason") {
		t.Fatalf("the same reason after a recovery = %+v, %v", note, ok)
	}

	ctx, cancel = context.WithCancel(t.Context())

	root, err := f.e.disk.OpenMirror(ctx, f.dir)
	if err != nil {
		t.Fatal(err)
	}

	passes := make(chan port.MirrorPass, 4)
	locked := make(chan bool, 1)

	go func() {
		held, ok := f.e.waitLock(ctx, f.spec, port.MirrorRunOptions{}, func(p port.MirrorPass) { passes <- p })
		if ok {
			held.Close()
		}

		locked <- ok
	}()

	if p := receive(t, passes); !errors.Is(p.Err, port.ErrMirrorBusy) {
		t.Fatal(p)
	}

	sleepers(t, tm, 1)
	root.Close()
	tm.Wake()

	if !receive(t, locked) {
		t.Fatal("lock was not retried")
	}

	cancel()
}

// advancingTimer is a clock double whose Sleep adds the duration to its time at once, so a test can measure the total
// wait without waiting. An optional sleep function runs after that.
type advancingTimer struct {
	at    time.Time
	sleep func(context.Context, time.Duration) error
}

// Now returns the time that the double has reached.
func (t *advancingTimer) Now() time.Time { return t.at }

// Sleep adds d to the time of the double and then returns the result of the optional sleep function, or the error of
// ctx.
func (t *advancingTimer) Sleep(ctx context.Context, d time.Duration) error {
	t.at = t.at.Add(d)
	if t.sleep != nil {
		return t.sleep(ctx, d)
	}

	return ctx.Err()
}

// TestSettleTimingAndCap pins that timing fills in the default poll, debounce and rescan, that a negative debounce
// becomes zero, that settle gives up waiting after maxQuiet when changes never stop, and that it returns false when
// the context is canceled or the sleep fails.
func TestSettleTimingAndCap(t *testing.T) {
	t.Parallel()
	f := setup(t)

	p, d, r := timing(port.MirrorRunOptions{})
	if p != DefaultPoll || d != DefaultDebounce || r != DefaultRescan {
		t.Fatal(p, d, r)
	}

	_, d, _ = timing(port.MirrorRunOptions{Debounce: -1})
	if d != 0 {
		t.Fatal(d)
	}

	wake := make(chan struct{}, 1)
	wake <- struct{}{}

	tm := &advancingTimer{at: now}
	f.e.timer = tm

	tm.sleep = func(context.Context, time.Duration) error { wake <- struct{}{}; return nil }
	if !f.e.settle(t.Context(), wake, 10*time.Second) || tm.at.Sub(now) != maxQuiet {
		t.Fatal(tm.at)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if f.e.settle(ctx, nil, time.Second) {
		t.Fatal("settled canceled context")
	}

	wake = make(chan struct{}, 1)
	wake <- struct{}{}

	tm.sleep = func(context.Context, time.Duration) error { return context.Canceled }

	if f.e.settle(t.Context(), wake, time.Second) {
		t.Fatal("ignored sleep failure")
	}
}

// TestWatchWholePassFailureRetriesAndCancellation pins that when a whole pass fails, Watch reports it, waits and
// tries again, that it returns nil when the context is canceled, and that a relative directory returns ErrMirrorSpec.
func TestWatchWholePassFailureRetriesAndCancellation(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.c.fail["list"] = errBoom

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	tm := porttest.NewTimer(now)
	f.e.timer = tm
	passes := make(chan port.MirrorPass, 10)

	done := make(chan error, 1)
	go func() {
		done <- f.e.Watch(ctx, f.spec, port.MirrorRunOptions{}, func(p port.MirrorPass) { passes <- p })
	}()

	if p := receive(t, passes); !errors.Is(p.Err, errBoom) {
		t.Fatal(p)
	}

	sleepers(t, tm, 2)
	tm.Wake()

	if p := receive(t, passes); !errors.Is(p.Err, errBoom) {
		t.Fatal(p)
	}

	cancel()

	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}

	f.spec.Dir = "relative"
	if err := f.e.Watch(t.Context(), f.spec, port.MirrorRunOptions{}, nil); !errors.Is(err, port.ErrMirrorSpec) {
		t.Fatal(err)
	}
}

// TestWatchWritingSchedulesAnotherPass pins that when a pass skips a file that was modified just now, Watch starts
// another pass without any event, and that pass uploads the file.
func TestWatchWritingSchedulesAnotherPass(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.write("a.pdf", "a")

	if err := os.Chtimes(filepath.Join(f.dir, "a.pdf"), now, now); err != nil {
		t.Fatal(err)
	}

	tm := porttest.NewTimer(now)
	f.e.timer = tm

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	passes := make(chan port.MirrorPass, 10)

	done := make(chan error, 1)
	go func() {
		done <- f.e.Watch(ctx, f.spec, port.MirrorRunOptions{}, func(p port.MirrorPass) { passes <- p })
	}()

	if p := receive(t, passes); !writing(p) {
		t.Fatal(p)
	}

	sleepers(t, tm, 2)
	tm.Wake()

	if p := receive(t, passes); !has(p, port.MirrorUpload) {
		t.Fatal(p)
	}

	cancel()
	receive(t, done)
}
