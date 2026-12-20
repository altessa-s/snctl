// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package prefetch

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/port"
)

// double is a Files, FileCache and LocalFiles fake with one 10-byte entry. Setting failure to a stage name makes
// that stage return an error, and it counts downloads, status calls and progress events.
type double struct {
	port.Files
	port.FileCache
	port.LocalFiles
	failure     string
	held        bool
	statusCalls int
	downloads   int
	progress    int
}

// err returns an error named stage when failure equals stage, and nil otherwise.
func (d *double) err(stage string) error {
	if d.failure == stage {
		return errors.New(stage)
	}

	return nil
}

// entry returns the single 10-byte file entry that the fake serves.
func (d *double) entry() port.Entry {
	n := int64(10)
	return port.Entry{Path: "test", Hash: "abcd", Size: &n}
}

// List returns the one entry (without a size when failure is "metadata") and the scope error when it is scripted.
func (d *double) List(context.Context, string, bool) ([]port.Entry, error) {
	e := d.entry()
	if d.failure == "metadata" {
		e.Size = nil
	}

	return []port.Entry{e}, d.err("scope")
}

// Stat returns the one entry, or the scripted stat error.
func (d *double) Stat(context.Context, string) (port.Entry, error) { return d.entry(), d.err("stat") }

// Download counts the call and returns a fixed path or the scripted download error.
func (d *double) Download(context.Context, port.Entry, port.Progress) (string, error) {
	d.downloads++
	return "file", d.err("download")
}

// Listing returns a listing confirmed at a fixed time, or the scripted listing error.
func (d *double) Listing() (port.Listing, error) {
	return port.Listing{Confirmed: time.Unix(1, 0)}, d.err("listing")
}

// Status counts the call and returns an empty status, failing on the second call when failure is "after" and on
// the first when it is "status".
func (d *double) Status() (port.CacheStatus, error) {
	d.statusCalls++
	if d.statusCalls > 1 && d.failure == "after" {
		return port.CacheStatus{}, errors.New("after")
	}

	return port.CacheStatus{}, d.err("status")
}

// LastSync reports that no sync was ever recorded.
func (d *double) LastSync() (port.SyncMark, bool) { return port.SyncMark{}, false }

// Holds reports whether Keep has stored the body, or the scripted holds error.
func (d *double) Holds(context.Context, port.Entry) (bool, error) { return d.held, d.err("holds") }

// Keep marks the body as held unless failure is "lost" (which simulates a cache that loses the file), and returns
// the scripted keep error.
func (d *double) Keep(context.Context, port.Entry, string) error {
	if d.failure != "lost" {
		d.held = true
	}

	return d.err("keep")
}

// Remove accepts any file without deleting it.
func (d *double) Remove(string) error { return nil }

// MarkSync returns the scripted mark error.
func (d *double) MarkSync(context.Context, port.SyncMark) error { return d.err("mark") }

// TestSyncFailures makes each stage of Sync fail in turn and pins that Sync returns an error, then checks a successful
// single-file sync (one fetch, one progress event) and that negative jobs and an exceeded budget are rejected.
func TestSyncFailures(t *testing.T) {
	if _, err := (Service{InitError: errors.New("busy cache")}).Sync(t.Context(), "/", port.SyncOptions{}); err == nil {
		t.Fatal("ignored cache initialization failure")
	}

	for _, stage := range []string{"scope", "holds", "listing", "status", "metadata", "download", "keep", "after", "lost", "mark"} {
		t.Run(stage, func(t *testing.T) {
			d := &double{failure: stage}

			s := Service{Cloud: d, Cache: d, Local: d}
			if _, err := s.Sync(t.Context(), "/", port.SyncOptions{Files: true}); err == nil {
				t.Fatal("accepted failure")
			}
		})
	}

	s := Service{}
	if _, err := s.Sync(t.Context(), "/", port.SyncOptions{}); err == nil {
		t.Fatal("nil cache")
	}

	d := &double{failure: "stat"}

	s = Service{Cloud: d, Cache: d, Local: d}
	if _, err := s.Sync(t.Context(), "test", port.SyncOptions{}); err == nil {
		t.Fatal("stat failure")
	}

	d.failure = ""

	r, err := s.Sync(t.Context(), "test", port.SyncOptions{Files: true, Jobs: 0, Progress: func(port.SyncProgress) { d.progress++ }})
	if err != nil || r.Fetched != 1 || d.downloads != 1 || d.progress != 1 {
		t.Fatalf("%+v %v %+v", r, err, d)
	}

	if _, err := s.Sync(t.Context(), "/", port.SyncOptions{Jobs: -1}); err == nil {
		t.Fatal("invalid jobs")
	}

	for _, source := range []string{"default", "config", "profile", "env"} {
		if err := overBudget(port.SyncReport{BudgetSource: source}, "test"); err == nil {
			t.Fatal("budget")
		}
	}
}

// currentCache wraps double so that LastSync reports a completed sync of "/" with files.
type currentCache struct{ *double }

// LastSync returns a sync mark for "/" with files, as if the previous sync were still current.
func (c currentCache) LastSync() (port.SyncMark, bool) {
	return port.SyncMark{Path: "/", Files: true}, true
}

// TestCurrentSyncValidatesOptionsAndCancellation pins that a sync whose last sync is current still rejects negative
// jobs with ErrArgument and returns context.Canceled when the context is canceled during the scan.
func TestCurrentSyncValidatesOptionsAndCancellation(t *testing.T) {
	d := &double{held: true}

	s := Service{Cloud: d, Cache: currentCache{d}, Local: d}
	if _, err := s.Sync(t.Context(), "/", port.SyncOptions{Jobs: -1}); !errors.Is(err, port.ErrArgument) {
		t.Errorf("current sync accepted negative jobs: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	s.Inspect = func(context.Context, port.Entry) { cancel() }

	defer cancel()

	if _, err := s.Sync(ctx, "/", port.SyncOptions{Files: true}); !errors.Is(err, context.Canceled) {
		t.Errorf("current sync lost cancellation: %v", err)
	}
}
