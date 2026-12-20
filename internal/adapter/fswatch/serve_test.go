// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package fswatch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/fsnotify/fsnotify"
)

// errBoom is the error that the failing watcher double returns from Add.
var errBoom = errors.New("boom")

// adds records the directories added, failing with err.
type adds struct {
	names []string
	err   error
}

// Add appends name to names without watching anything and returns err.
func (a *adds) Add(name string) error {
	a.names = append(a.names, name)
	return a.err
}

// The watcher's failures end the watch: lost events, any other error, a
// channel closed, a directory made that cannot be watched.
func TestServeEnds(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "made"), 0o700); err != nil {
		t.Fatal(err)
	}

	run := func(a *adds, ev *fsnotify.Event, err error, closeEvents, closeErrs bool) error {
		events, errs := make(chan fsnotify.Event, 1), make(chan error, 1)

		switch {
		case ev != nil:
			events <- *ev
		case err != nil:
			errs <- err
		case closeEvents:
			close(events)
		case closeErrs:
			close(errs)
		}

		return tree{w: a, dir: dir}.serve(t.Context(), events, errs, func() {})
	}
	if err := run(&adds{}, nil, fsnotify.ErrEventOverflow, false, false); !errors.Is(err, ErrLost) {
		t.Fatal(err)
	}

	if err := run(&adds{}, nil, errBoom, false, false); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}

	if err := run(&adds{}, nil, nil, true, false); !errors.Is(err, fs.ErrClosed) {
		t.Fatal(err)
	}

	if err := run(&adds{}, nil, nil, false, true); !errors.Is(err, fs.ErrClosed) {
		t.Fatal(err)
	}

	made := fsnotify.Event{Name: filepath.Join(dir, "made"), Op: fsnotify.Create}
	if err := run(&adds{err: errBoom}, &made, nil, false, false); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
}

// Events of the directory itself, and outside it, are no change; a
// directory gone before it is added is passed over.
func TestServeFilters(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	events := make(chan fsnotify.Event, 4)
	events <- fsnotify.Event{Name: dir, Op: fsnotify.Write}

	events <- fsnotify.Event{Name: filepath.Join(dir, "gone"), Op: fsnotify.Create}

	ctx, cancel := context.WithCancel(t.Context())
	changes := 0
	a := &adds{}

	err := tree{w: a, dir: dir}.serve(ctx, events, make(chan error), func() {
		changes++

		cancel()
	})
	if err != nil || changes != 1 || len(a.names) != 0 {
		t.Fatal(err, changes, a.names)
	}

	if err = (tree{w: &adds{err: fs.ErrNotExist}, dir: dir}).add(dir); err != nil {
		t.Fatal(err)
	}
}

// add watches the directories, passes over files and the skipped ones,
// and fails on a directory it cannot read or watch.
func TestAdd(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, sub := range []string{"a/b", "skip/deep"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "a", "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	skip := func(rel string) bool { return rel == "skip" }

	a := &adds{}
	if err := (tree{w: a, dir: dir, skip: skip}).add(dir); err != nil || len(a.names) != 3 {
		t.Fatal(err, a.names)
	}

	if rel, skipped := (tree{dir: dir, skip: skip}).rel(filepath.Join(dir, "skip", "deep", "x")); !skipped || rel != "skip/deep/x" {
		t.Fatal(rel, skipped)
	}

	if err := (tree{w: &adds{err: errBoom}, dir: dir}).add(dir); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}

	if os.Getuid() == 0 {
		return
	}

	locked := filepath.Join(dir, "a")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	if err := (tree{w: &adds{}, dir: dir}).add(dir); err == nil && filepath.Separator == '/' {
		t.Fatal("an unreadable directory was watched")
	}
}

// A watcher that holds a descriptor per file (kqueue) watches no more than
// its budget: a tree past it, or files made past it, end the watch, and
// the mirror falls back to polling rather than run out of descriptors.
func TestBudget(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for _, name := range []string{"a.pdf", "b.pdf", "c.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := (tree{w: &adds{}, dir: dir, budget: 3, watched: make(map[string]bool)}).add(dir); !errors.Is(err, ErrTooMany) {
		t.Fatal(err)
	}

	within := tree{w: &adds{}, dir: dir, budget: 5, watched: make(map[string]bool)}
	if err := within.add(dir); err != nil {
		t.Fatal(err)
	}

	events := make(chan fsnotify.Event, 2)
	events <- fsnotify.Event{Name: filepath.Join(dir, "d.pdf"), Op: fsnotify.Create}

	events <- fsnotify.Event{Name: filepath.Join(dir, "e.pdf"), Op: fsnotify.Create}

	changes := 0
	if err := within.serve(t.Context(), events, make(chan error), func() { changes++ }); !errors.Is(err, ErrTooMany) || changes != 1 {
		t.Fatal(err, changes)
	}

	if handleBudget() < 0 {
		t.Fatal(handleBudget())
	}
}

// TestBudgetReclaimsRemovedPaths pins that with a budget of two, creating and removing entries in a loop never
// exhausts the budget, that every event still counts as a change, and that forget drops a removed subtree.
func TestBudgetReclaimsRemovedPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	watched := tree{w: &adds{}, dir: dir, budget: 2, watched: make(map[string]bool)}
	if err := watched.add(dir); err != nil {
		t.Fatal(err)
	}

	events := make(chan fsnotify.Event, 8)

	name := filepath.Join(dir, "temporary")
	for i, op := range []fsnotify.Op{fsnotify.Create, fsnotify.Create, fsnotify.Remove, fsnotify.Remove, fsnotify.Create, fsnotify.Rename, fsnotify.Create} {
		entry := name
		if i >= 4 {
			entry += "-second"
		}

		if i == 6 {
			entry = name + "-third"
		}

		events <- fsnotify.Event{Name: entry, Op: op}
	}

	close(events)

	changes := 0

	err := watched.serve(t.Context(), events, make(chan error), func() { changes++ })
	if !errors.Is(err, fs.ErrClosed) || changes != 7 {
		t.Fatal(err, changes)
	}

	watched.forget(name + "-third")
	watched.watched[filepath.Join(name, "child")] = true
	watched.forget(name)

	if len(watched.watched) != 1 {
		t.Fatal(watched.watched)
	}
}
