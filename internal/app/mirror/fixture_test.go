// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package mirror

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/adapter/localfs"
	"github.com/altessa-s/snctl/internal/app/files"
	"github.com/altessa-s/snctl/internal/port"
)

// errBoom is the error that the cloud double returns for an operation that a test put in its fail map.
var errBoom = errors.New("fixture failure")

// now is the time that the timer double always reports. Files that the tests write are dated an hour before it, so
// they count as settled.
var now = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

// cloud is an in-memory double of the cloud file service. It keeps entries and bodies in maps and can fail a named
// operation, hold the sync lock, and feed scripted events. The real service talks to the Supernote cloud.
type cloud struct {
	port.Files
	mu                sync.Mutex
	entries           map[string]port.Entry
	data              map[string]string
	trash             []port.Entry
	next              int
	fail              map[string]error
	afterUpload       func()
	afterDelete       func()
	feed              chan port.Change
	listings          int
	locked            bool
	refuseLockedMoves bool
}

// seed adds an entry with an ID taken from a counter, the MD5 of body as its hash, and body as its content. The body
// "<folder>" makes it a folder. It returns the entry.
func (c *cloud) seed(name, body string) port.Entry {
	c.next++
	sum := md5.Sum([]byte(body))
	size := int64(len(body))

	en := port.Entry{ID: fmt.Sprint(c.next), Path: strings.Trim(name, "/"), Name: path.Base(name), Size: &size, Hash: hex.EncodeToString(sum[:])}
	if body == "<folder>" {
		en.Folder = true
	}

	c.entries[en.ID], c.data[en.ID] = en, body

	return en
}

// List counts the call, then returns all entries. It ignores the folder and the recursion flag, and fails when the
// "list" operation is set to fail.
func (c *cloud) List(ctx context.Context, _ string, _ bool) ([]port.Entry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.listings++

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := c.fail["list"]; err != nil {
		return nil, err
	}

	out := make([]port.Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e)
	}

	return out, nil
}

// Stat returns the entry whose path or ID equals name, or port.ErrNotFound. It fails when the "stat" operation is set
// to fail.
func (c *cloud) Stat(_ context.Context, name string) (port.Entry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.fail["stat"]; err != nil {
		return port.Entry{}, err
	}

	for _, e := range c.entries {
		if e.Path == strings.Trim(name, "/") || e.ID == name {
			return e, nil
		}
	}

	return port.Entry{}, port.ErrNotFound
}

// Upload reads the local file and adds it as a new entry at target, then runs the afterUpload hook. It never replaces
// an entry, so an upload over an existing path gives a second entry.
func (c *cloud) Upload(ctx context.Context, local, target string, _ port.Progress) (port.Entry, error) {
	if err := c.fail["upload"]; err != nil {
		return port.Entry{}, err
	}

	data, err := os.ReadFile(local)
	if err != nil {
		return port.Entry{}, err
	}

	c.mu.Lock()
	e := c.seed(target, string(data))
	c.mu.Unlock()

	if c.afterUpload != nil {
		c.afterUpload()
	}

	return e, ctx.Err()
}

// Download stages the stored body of e in a temporary file and returns its path. It does not check that e still
// exists.
func (c *cloud) Download(_ context.Context, e port.Entry, _ port.Progress) (string, error) {
	if err := c.fail["download"]; err != nil {
		return "", err
	}

	return localfs.Files{}.Stage(strings.NewReader(c.data[e.ID]))
}

// Mkdir adds a folder entry at name. It does not create parent folders.
func (c *cloud) Mkdir(_ context.Context, name string) (port.Entry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.fail["mkdir"]; err != nil {
		return port.Entry{}, err
	}

	return c.seed(strings.Trim(name, "/"), "<folder>"), nil
}

// Move gives e and its descendants the new path prefix to. It returns port.ErrBusy while the sync lock is held and
// refuseLockedMoves is set.
func (c *cloud) Move(_ context.Context, e port.Entry, to string) error {
	if err := c.fail["move"]; err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.locked && c.refuseLockedMoves {
		return port.ErrBusy
	}

	for id, ch := range c.entries {
		if id == e.ID || strings.HasPrefix(ch.Path, e.Path+"/") {
			ch.Path = strings.Trim(to, "/") + strings.TrimPrefix(ch.Path, e.Path)
			ch.Name = path.Base(ch.Path)
			c.entries[id] = ch
		}
	}

	return nil
}

// Delete moves e to the double's trash list and runs the afterDelete hook. It returns port.ErrBusy while the sync
// lock is held, and panics on a permanent delete because the mirror must only trash.
func (c *cloud) Delete(_ context.Context, e port.Entry, permanent bool) error {
	if permanent {
		panic("permanent delete")
	}

	if err := c.fail["delete"]; err != nil {
		return err
	}

	c.mu.Lock()
	if c.locked {
		c.mu.Unlock()
		return port.ErrBusy
	}

	delete(c.entries, e.ID)
	c.trash = append(c.trash, e)
	c.mu.Unlock()

	if c.afterDelete != nil {
		c.afterDelete()
	}

	return nil
}

// WithSyncLock marks the double as locked while f runs, so that Move and Delete can see the lock. The real lock is a
// cross-process lock.
func (c *cloud) WithSyncLock(ctx context.Context, f func(context.Context) error) error {
	if err := c.fail["lock"]; err != nil {
		return err
	}

	c.mu.Lock()
	c.locked = true

	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.locked = false; c.mu.Unlock() }()

	return f(ctx)
}

// Watch yields the changes that a test sends on the feed channel, until ctx ends or the consumer stops.
func (c *cloud) Watch(ctx context.Context) iter.Seq2[port.Change, error] {
	return func(yield func(port.Change, error) bool) {
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-c.feed:
				if !yield(ev, nil) {
					return
				}
			}
		}
	}
}

// noteRender is a notebook double that renders a fixed PDF stub and returns the same configured error from Render and
// Read. The real service reads and draws a .note file.
type noteRender struct {
	port.Notebooks
	err error
}

// Render writes the stub text "%PDF notebook" to target and returns it as the rendered path, or returns n.err.
func (n noteRender) Render(_ context.Context, _, target string, _ port.RenderOptions) (port.RenderReport, error) {
	if n.err != nil {
		return port.RenderReport{}, n.err
	}

	return port.RenderReport{Path: target}, os.WriteFile(target, []byte("%PDF notebook"), 0o600)
}

// Read returns an empty notebook, or n.err. The empty notebook has no recognition text.
func (n noteRender) Read(context.Context, string, []int, port.Progress) (port.Notebook, error) {
	return port.Notebook{}, n.err
}

// noWatcher is a directory watcher double that never reports a change, so that only polling and the events of the
// cloud double start passes.
type noWatcher struct{}

// Watch blocks until ctx ends and then returns nil.
func (noWatcher) Watch(ctx context.Context, _ string, _ func(string) bool, _, _ func()) error {
	<-ctx.Done()
	return nil
}

// timer is a clock double. Now always returns the same time, but Sleep still waits for the duration, unlike a fake
// that skips time.
type timer struct{}

// Now returns the fixed time now.
func (timer) Now() time.Time { return now }

// Sleep waits for d or until ctx ends, and returns ctx's error in that case.
func (timer) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// fixture bundles one engine, its cloud double and a temporary mirror directory with the spec for the papers folder.
type fixture struct {
	t    *testing.T
	c    *cloud
	e    *Engine
	dir  string
	spec port.MirrorSpec
}

// setup returns a fixture whose cloud already holds the folder DOCUMENT/Document/Papers and whose engine uses the
// real local file system for the temporary directory.
func setup(t *testing.T) *fixture {
	t.Helper()

	c := &cloud{entries: map[string]port.Entry{}, data: map[string]string{}, fail: map[string]error{}, feed: make(chan port.Change, 100)}
	c.refuseLockedMoves = os.Getenv("SNCTL_TEST_REFUSE_LOCKED_MOVES") == "1"
	c.seed("DOCUMENT", "<folder>")
	c.seed("DOCUMENT/Document", "<folder>")
	c.seed("DOCUMENT/Document/Papers", "<folder>")

	disk := localfs.Files{}
	writer := files.Service{Cloud: c, Local: disk, Disk: disk, Lock: c}
	dir := t.TempDir()
	e := NewEngine(Deps{LibraryVersions: "reader1/render1", Cloud: c, Upload: writer, Library: writer, Files: disk, Disk: disk, Notes: noteRender{}, Feed: c, Dirs: noWatcher{}, Timer: timer{}, Lock: c})

	return &fixture{t: t, c: c, e: e, dir: dir, spec: port.MirrorSpec{Name: "papers", Dir: dir, Folder: "/DOCUMENT/Document/Papers", Profile: "default"}}
}

// write creates or replaces the file rel in the mirror directory with body, creating parents, and dates it an hour
// before now so that it is settled.
func (f *fixture) write(rel, body string) {
	f.t.Helper()

	name := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		f.t.Fatal(err)
	}

	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}

	if err := os.Chtimes(name, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		f.t.Fatal(err)
	}
}

// read returns the content of the file rel in the mirror directory and fails the test when it cannot be read.
func (f *fixture) read(rel string) string {
	f.t.Helper()

	b, err := os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(rel)))
	if err != nil {
		f.t.Fatal(err)
	}

	return string(b)
}

// pass runs one engine pass with the options o and fails the test when the pass returns an error.
func (f *fixture) pass(o port.MirrorRunOptions) port.MirrorPass {
	f.t.Helper()

	p, err := f.e.Pass(f.t.Context(), f.spec, o)
	if err != nil {
		f.t.Fatalf("%+v: %v", p, err)
	}

	return p
}

// remote returns the cloud entry of rel below the papers folder and fails the test when it is missing.
func (f *fixture) remote(rel string) port.Entry {
	f.t.Helper()

	e, err := f.c.Stat(f.t.Context(), "DOCUMENT/Document/Papers/"+rel)
	if err != nil {
		f.t.Fatal(err)
	}

	return e
}

// remoteChange replaces the body and the hash of the cloud file rel in place, as if another device had edited it,
// keeping its ID and path.
func (f *fixture) remoteChange(rel, body string) {
	old := f.remote(rel)
	sum := md5.Sum([]byte(body))
	size := int64(len(body))
	old.Hash, old.Size = hex.EncodeToString(sum[:]), &size
	f.c.entries[old.ID], f.c.data[old.ID] = old, body
}

// has reports whether any action of the pass p has the kind k.
func has(p port.MirrorPass, k port.MirrorActionKind) bool {
	for _, a := range p.Actions {
		if a.Kind == k {
			return true
		}
	}

	return false
}
