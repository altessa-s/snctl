// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package mirror_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/adapter/localfs"
	"github.com/altessa-s/snctl/internal/app/mirror"
	"github.com/altessa-s/snctl/internal/port"
	"github.com/altessa-s/snctl/internal/porttest"
)

// mirrorConfig is config.toml's mirrors in memory.
type mirrorConfig struct {
	mu      sync.Mutex
	specs   []port.MirrorSpec
	fail    error
	removed bool
}

// Mirrors returns a copy of the stored specs and the configured error, so a test can make the configuration
// unreadable.
func (c *mirrorConfig) Mirrors() ([]port.MirrorSpec, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.specs), c.fail
}

// AddMirror appends spec to the stored specs without checking it. The service validates specs before it calls this.
func (c *mirrorConfig) AddMirror(_ context.Context, spec port.MirrorSpec) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.specs = append(c.specs, spec)

	return nil
}

// RemoveMirror deletes the spec with that name and reports whether one was there. It reports false when the removed
// field is set, which simulates a mirror that another process deleted first.
func (c *mirrorConfig) RemoveMirror(_ context.Context, name string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	n := len(c.specs)
	c.specs = slices.DeleteFunc(c.specs, func(s port.MirrorSpec) bool { return s.Name == name })

	return len(c.specs) < n && !c.removed, nil
}

// set replaces all stored specs, so a test can change the configuration while a watch is running.
func (c *mirrorConfig) set(specs ...port.MirrorSpec) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.specs = specs
}

// engine records the passes and watches asked of it.
type engine struct {
	mu      sync.Mutex
	profile string
	passes  []string
	fail    map[string]error
	watched chan string
	stopped chan string
}

// Pass records "profile:name" for the call and returns a pass that carries the error that is configured for that
// mirror.
func (e *engine) Pass(_ context.Context, spec port.MirrorSpec, _ port.MirrorRunOptions) (port.MirrorPass, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.passes = append(e.passes, e.profile+":"+spec.Name)
	err := e.fail[spec.Name]

	return port.MirrorPass{Mirror: spec.Name, Err: err}, err
}

// Watch returns the configured error for the mirror, or else reports one pass, announces "name@folder" on watched,
// waits until ctx ends and announces the name on stopped.
func (e *engine) Watch(ctx context.Context, spec port.MirrorSpec, _ port.MirrorRunOptions, on func(port.MirrorPass)) error {
	if err := e.fail[spec.Name]; err != nil {
		return err
	}

	on(port.MirrorPass{Mirror: spec.Name})

	e.watched <- spec.Name + "@" + spec.Folder

	<-ctx.Done()

	e.stopped <- spec.Name

	return nil
}

// engines opens an engine per profile, failing for the profile "bad",
// and for any the first failOpens times.
type engines struct {
	mu        sync.Mutex
	open      map[string]*engine
	released  int
	fail      map[string]error
	failOpens int
	watched   chan string
	stopped   chan string
}

// newEngines returns an engines double with no engine opened and buffered watched and stopped channels.
func newEngines() *engines {
	return &engines{open: map[string]*engine{}, watched: make(chan string, 16), stopped: make(chan string, 16)}
}

// Open returns an engine for profile and a release function that counts the release. It fails for the profile "bad"
// and for the first failOpens calls.
func (e *engines) Open(profile string) (port.MirrorEngine, func() error, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if profile == "bad" {
		return nil, nil, errBoom
	}

	if e.failOpens > 0 {
		e.failOpens--
		return nil, nil, errBoom
	}

	eng := &engine{profile: profile, fail: e.fail, watched: e.watched, stopped: e.stopped}
	e.open[profile] = eng

	return eng, func() error {
		e.mu.Lock()
		defer e.mu.Unlock()

		e.released++

		return nil
	}, nil
}

// service is the mirrors use case over doubles.
type service struct {
	s       *mirror.Service
	config  *mirrorConfig
	engines *engines
	dir     string
	timer   *porttest.Timer
}

// newService builds a mirror.Service over the in-memory configuration, the engine doubles, the real local file
// system, a test timer and a temporary directory that holds the folders a, a/sub, b and c.
func newService(t *testing.T) service {
	t.Helper()

	files := localfs.Files{}

	dir := t.TempDir()
	for _, d := range []string{"a/sub", "b", "c"} {
		if err := files.MkdirAll(filepath.Join(dir, d)); err != nil {
			t.Fatal(err)
		}
	}

	cfg, eng, timer := &mirrorConfig{}, newEngines(), porttest.NewTimer(now)

	return service{
		s: mirror.NewService(cfg, eng, files, files, timer), config: cfg, engines: eng, dir: dir, timer: timer,
	}
}

// TestNewServicePanicsOnNil pins that NewService and NewAutostart panic with a message that names the dependency that
// is nil.
func TestNewServicePanicsOnNil(t *testing.T) {
	t.Parallel()

	files := localfs.Files{}

	cases := map[string]func(){
		"MirrorConfig": func() {
			mirror.NewService(nil, newEngines(), files, files, porttest.NewTimer(now))
		},
		"MirrorEngines": func() {
			mirror.NewService(&mirrorConfig{}, nil, files, files, porttest.NewTimer(now))
		},
		"LocalFiles": func() {
			mirror.NewService(&mirrorConfig{}, newEngines(), nil, files, porttest.NewTimer(now))
		},
		"MirrorFiles":            func() { mirror.NewService(&mirrorConfig{}, newEngines(), files, nil, porttest.NewTimer(now)) },
		"Timer":                  func() { mirror.NewService(&mirrorConfig{}, newEngines(), files, files, nil) },
		"Autostart":              func() { mirror.NewAutostart(nil, "snctl", nil, porttest.NewTimer(now)) },
		"Timer of the autostart": func() { mirror.NewAutostart(&autostart{}, "snctl", nil, nil) },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			defer func() {
				if r := recover(); r == nil || !strings.Contains(r.(string), strings.Fields(name)[0]) {
					t.Fatalf("%v", r)
				}
			}()

			build()
		})
	}
}

// Add checks a definition, and refuses one that overlaps another mirror.
func TestAdd(t *testing.T) {
	t.Parallel()
	s := newService(t)
	ctx := t.Context()

	added, err := s.s.Add(ctx, port.MirrorSpec{Name: "a", Dir: s.path("a") + string(filepath.Separator), Folder: "/EXPORT/A/", Profile: "default"})
	if err != nil || added.Dir != s.path("a") || added.Folder != "/EXPORT/A" {
		t.Fatalf("%+v %v", added, err)
	}

	for name, c := range map[string]struct {
		spec port.MirrorSpec
		want error
	}{
		"no name":      {port.MirrorSpec{Dir: s.path("b"), Folder: "/EXPORT/B"}, port.ErrMirrorSpec},
		"bad name":     {port.MirrorSpec{Name: "B!", Dir: s.path("b"), Folder: "/EXPORT/B"}, port.ErrMirrorSpec},
		"relative dir": {port.MirrorSpec{Name: "b", Dir: "b", Folder: "/EXPORT/B"}, port.ErrMirrorSpec},
		"empty folder": {port.MirrorSpec{Name: "b", Dir: s.path("b")}, port.ErrMirrorSpec},
		"missing dir":  {port.MirrorSpec{Name: "b", Dir: s.path("nowhere"), Folder: "/EXPORT/B"}, fs.ErrNotExist},
		"same name":    {port.MirrorSpec{Name: "a", Dir: s.path("b"), Folder: "/EXPORT/B"}, port.ErrMirrorExists},
		"inner dir":    {port.MirrorSpec{Name: "b", Dir: filepath.ToSlash(s.path("a/sub")), Folder: "/EXPORT/B"}, port.ErrMirrorExists},
		"inner folder": {port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/EXPORT/a/sub", Profile: "default"}, port.ErrMirrorExists},
		"outer folder": {port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/"}, port.ErrMirrorSpec},
	} {
		if _, err := s.s.Add(ctx, c.spec); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	if _, err := s.s.Add(ctx, port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/EXPORT/A", Profile: "work"}); err != nil {
		t.Fatalf("another profile's folder: %v", err)
	}

	s.config.fail = errBoom
	if _, err := s.s.Add(ctx, port.MirrorSpec{Name: "c", Dir: s.path("c"), Folder: "/EXPORT/C"}); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
}

// TestCloudFolderForms pins that cloud folders written with or without a leading slash, with doubled slashes or with
// ".." are stored in the form "/DOCUMENT/Document/X", and that a stored spec in either spelling still makes a
// subfolder overlap and still runs.
func TestCloudFolderForms(t *testing.T) {
	for _, folder := range []string{"DOCUMENT/Document/X", "/DOCUMENT/Document/X", "DOCUMENT//Document/old/../X/"} {
		t.Run(folder, func(t *testing.T) {
			s := newService(t)

			got, err := s.s.Add(t.Context(), port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: folder})
			if err != nil || got.Folder != "/DOCUMENT/Document/X" || s.config.specs[0].Folder != got.Folder {
				t.Fatal(got, err)
			}
		})
	}

	for _, folder := range []string{"DOCUMENT/Document/X", "/DOCUMENT/Document/X"} {
		t.Run("existing "+folder, func(t *testing.T) {
			s := newService(t)
			s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: folder})

			_, err := s.s.Add(t.Context(), port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/DOCUMENT/Document/X/sub"})
			if !errors.Is(err, port.ErrMirrorExists) {
				t.Fatal(err)
			}

			if err = s.s.Run(t.Context(), port.MirrorSelection{All: true}, port.MirrorRunOptions{}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Remove forgets a definition, and names one that is not there.
func TestRemove(t *testing.T) {
	t.Parallel()
	s := newService(t)
	s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"})

	spec, err := s.s.Remove(t.Context(), "a")
	if err != nil || spec.Dir != s.path("a") {
		t.Fatalf("%+v %v", spec, err)
	}

	if _, err = s.s.Remove(t.Context(), "a"); !errors.Is(err, port.ErrNoMirror) {
		t.Fatal(err)
	}

	s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"})

	s.config.removed = true
	if _, err = s.s.Remove(t.Context(), "a"); !errors.Is(err, port.ErrNoMirror) {
		t.Fatal(err)
	}

	s.config.fail = errBoom
	if _, err = s.s.Remove(t.Context(), "a"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
}

// Run makes a pass of each mirror selected, each on its profile's engine;
// one that fails stops no other.
func TestRun(t *testing.T) {
	t.Parallel()
	s := newService(t)
	s.config.set(
		port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"},
		port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/EXPORT/B", Profile: "work"},
		port.MirrorSpec{Name: "c", Dir: s.path("c"), Folder: "/EXPORT/C", Profile: "bad"},
	)
	s.engines.fail = map[string]error{"a": errBoom}

	var reported []string

	err := s.s.Run(t.Context(), port.MirrorSelection{All: true}, port.MirrorRunOptions{}, func(p port.MirrorPass) { reported = append(reported, p.Mirror) })
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "a: boom") || !strings.Contains(err.Error(), "c: profile bad: boom") {
		t.Fatal(err)
	}

	if strings.Join(reported, " ") != "a b c" || s.engines.released != 2 {
		t.Fatalf("%v %d", reported, s.engines.released)
	}

	if got := s.engines.open[""].passes; len(got) != 1 || got[0] != ":a" {
		t.Fatal(got)
	}

	if err = s.s.Run(t.Context(), port.MirrorSelection{Names: []string{"b"}}, port.MirrorRunOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	if err = s.s.Run(t.Context(), port.MirrorSelection{Names: []string{"z"}}, port.MirrorRunOptions{}, nil); !errors.Is(err, port.ErrNoMirror) {
		t.Fatal(err)
	}

	adHoc := port.MirrorSpec{Dir: "relative", Folder: "/EXPORT/X"}
	if err = s.s.Run(t.Context(), port.MirrorSelection{AdHoc: &adHoc}, port.MirrorRunOptions{}, nil); !errors.Is(err, port.ErrMirrorSpec) {
		t.Fatal(err)
	}

	adHoc.Dir = s.path("a")
	if err = s.s.Run(t.Context(), port.MirrorSelection{AdHoc: &adHoc}, port.MirrorRunOptions{}, nil); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err = s.s.Run(ctx, port.MirrorSelection{All: true}, port.MirrorRunOptions{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	s.config.fail = errBoom
	if err = s.s.Run(t.Context(), port.MirrorSelection{All: true}, port.MirrorRunOptions{}, nil); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
}

// A watch of every mirror reads config.toml again, and starts, restarts
// and stops the mirrors added, changed and removed.
func TestRunWatchesEveryMirror(t *testing.T) {
	t.Parallel()
	s := newService(t)
	s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"}, port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/EXPORT/B"},
		port.MirrorSpec{Name: "bad", Dir: s.path("c"), Folder: "/EXPORT/C", Profile: "bad"})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	failed := make(chan string, 16)

	done := make(chan error, 1)
	go func() {
		done <- s.s.Run(ctx, port.MirrorSelection{All: true}, port.MirrorRunOptions{Watch: true}, func(p port.MirrorPass) {
			if p.Err != nil {
				failed <- p.Mirror
			}
		})
	}()

	if got := recv(t, failed); got != "bad" {
		t.Fatal(got)
	}

	got := []string{recv(t, s.engines.watched), recv(t, s.engines.watched)}
	slices.Sort(got)

	if strings.Join(got, " ") != "a@/EXPORT/A b@/EXPORT/B" {
		t.Fatal(got)
	}
	// b changes its folder, a goes, c comes; bad, which waits to try its
	// engine again, goes too.
	s.config.set(port.MirrorSpec{Name: "b", Dir: s.path("b"), Folder: "/EXPORT/B2"}, port.MirrorSpec{Name: "c", Dir: s.path("c"), Folder: "/EXPORT/C"})

	if !s.timer.WaitSleepers(ctx, 2) {
		t.Fatal("no sleeper")
	}

	s.timer.Wake()
	stopped := []string{recv(t, s.engines.stopped), recv(t, s.engines.stopped)}
	slices.Sort(stopped)

	if strings.Join(stopped, " ") != "a b" {
		t.Fatal(stopped)
	}

	got = []string{recv(t, s.engines.watched), recv(t, s.engines.watched)}
	slices.Sort(got)

	if strings.Join(got, " ") != "b@/EXPORT/B2 c@/EXPORT/C" {
		t.Fatal(got)
	}
	// config.toml unreadable: the mirrors keep running, and it is said.
	s.config.fail = errBoom
	if !s.timer.WaitSleepers(ctx, 1) {
		t.Fatal("no sleeper")
	}

	s.timer.Wake()

	got1 := recv(t, failed)
	for got1 == "bad" {
		got1 = recv(t, failed)
	}

	if got1 != "config.toml" {
		t.Fatal(got1)
	}

	cancel()

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A watch of named mirrors runs them until the context ends.
func TestRunWatchesNamedMirrors(t *testing.T) {
	t.Parallel()
	s := newService(t)
	s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"})
	s.engines.fail = map[string]error{}
	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan error, 1)
	go func() {
		done <- s.s.Run(ctx, port.MirrorSelection{Names: []string{"a"}}, port.MirrorRunOptions{Watch: true}, nil)
	}()

	recv(t, s.engines.watched)
	cancel()

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	recv(t, s.engines.stopped)
}

// recv returns the next value from ch, and fails the test when nothing arrives within ten seconds.
func recv(t *testing.T, ch chan string) string {
	t.Helper()

	select {
	case s := <-ch:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("nothing came")
		return ""
	}
}

// autostart is the service manager in memory.
type autostart struct {
	spec    port.ServiceSpec
	log     []string
	reads   int
	fail    error
	openErr error
}

// Install stores spec and returns info marked as installed, or the configured error.
func (a *autostart) Install(_ context.Context, spec port.ServiceSpec) (port.ServiceInfo, error) {
	a.spec = spec
	return port.ServiceInfo{Installed: true}, a.fail
}

// Uninstall returns empty service information and the configured error.
func (a *autostart) Uninstall(context.Context) (port.ServiceInfo, error) {
	return port.ServiceInfo{}, a.fail
}

// Status returns service information marked as running and the configured error.
func (a *autostart) Status(context.Context) (port.ServiceInfo, error) {
	return port.ServiceInfo{Running: true}, a.fail
}

// OpenLog returns no writer and the configured open error.
func (a *autostart) OpenLog() (io.WriteCloser, error) { return nil, a.openErr }

// ReadLog returns the last n lines of the stored log, the number of stored lines and the configured error.
func (a *autostart) ReadLog(lines int) ([]string, int64, error) {
	return a.log[max(len(a.log)-lines, 0):], int64(len(a.log)), a.fail
}

// ReadLogFrom returns the stored log from offset after appending the line "new" on the first call, and nothing on
// later calls. It returns the configured error on those later calls.
func (a *autostart) ReadLogFrom(offset int64) ([]string, int64, error) {
	a.reads++
	if a.reads > 1 {
		return nil, offset, a.fail
	}

	a.log = append(a.log, "new")

	return a.log[offset:], int64(len(a.log)), nil
}

// The service runs this snctl as the service, with the environment kept.
func TestAutostart(t *testing.T) {
	t.Parallel()

	a := &autostart{log: []string{"one", "two", "three"}}
	timer := porttest.NewTimer(now)
	s := mirror.NewAutostart(a, "/bin/snctl", map[string]string{"RMCTL_CONFIG_DIR": "/c"}, timer)

	info, err := s.Install(t.Context())
	if err != nil || !info.Installed || a.spec.Program != "/bin/snctl" || strings.Join(a.spec.Args, " ") != "mirror run --service" ||
		a.spec.Env["RMCTL_CONFIG_DIR"] != "/c" {
		t.Fatalf("%+v %+v %v", info, a.spec, err)
	}

	if info, err = s.Status(t.Context()); err != nil || !info.Running {
		t.Fatal(info, err)
	}

	if _, err = s.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}

	a.openErr = errBoom
	if _, err = s.OpenLog(); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}

	var lines []string
	if err = s.Log(t.Context(), 2, false, func(l string) { lines = append(lines, l) }); err != nil || strings.Join(lines, " ") != "two three" {
		t.Fatal(lines, err)
	}
	// Following: the lines added come, until the log fails.
	lines = nil
	a.fail = nil

	done := make(chan error, 1)
	go func() { done <- s.Log(t.Context(), 1, true, func(l string) { lines = append(lines, l) }) }()

	if !timer.WaitSleepers(t.Context(), 1) {
		t.Fatal("no sleeper")
	}

	a.fail = errBoom

	timer.Wake()

	if !timer.WaitSleepers(t.Context(), 1) {
		t.Fatal("no sleeper")
	}

	timer.Wake()

	if err = <-done; !errors.Is(err, errBoom) || strings.Join(lines, " ") != "three new" {
		t.Fatal(lines, err)
	}

	a.fail = errBoom
	if err = s.Log(t.Context(), 1, false, nil); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
}

// errBoom is the error that the service doubles of the external test package return.
var errBoom = errors.New("boom")

// now is the time that the test timer starts at.
var now = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

// path returns the path of name inside the temporary directory of the service double.
func (s service) path(name string) string { return filepath.Join(s.dir, name) }

// TestListLocalStateAndFailures pins that List counts one local change for a mirror directory with a new file,
// reports an error for a directory that is missing or has a damaged journal, and returns the configuration error.
func TestListLocalStateAndFailures(t *testing.T) {
	t.Parallel()
	s := newService(t)
	s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"}, port.MirrorSpec{Name: "gone", Dir: s.path("gone"), Folder: "/EXPORT/G"})

	if err := os.WriteFile(s.path("a/a.pdf"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}

	states, err := s.s.List(t.Context())
	if err != nil || len(states) != 2 || states[0].LocalChanges != 1 || states[1].Err == nil {
		t.Fatal(states, err)
	}

	if err = os.WriteFile(s.path("a/.snctl-mirror.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	states, err = s.s.List(t.Context())
	if err != nil || states[0].Err == nil {
		t.Fatal(states, err)
	}

	s.config.fail = errBoom
	if _, err = s.s.List(t.Context()); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
}

// TestOverlappingDefinitionsAreRefused pins that two configured mirrors whose directories nest each get a failed pass
// with ErrMirrorExists, and that a watch reports the same error and can be stopped.
func TestOverlappingDefinitionsAreRefused(t *testing.T) {
	t.Parallel()
	s := newService(t)
	s.config.set(port.MirrorSpec{Name: "a", Dir: s.path("a"), Folder: "/EXPORT/A"}, port.MirrorSpec{Name: "b", Dir: filepath.ToSlash(s.path("a/sub")), Folder: "/EXPORT/B"})

	var passes []port.MirrorPass

	err := s.s.Run(t.Context(), port.MirrorSelection{All: true}, port.MirrorRunOptions{}, func(p port.MirrorPass) { passes = append(passes, p) })
	if !errors.Is(err, port.ErrMirrorExists) || len(passes) != 2 {
		t.Fatal(passes, err)
	}

	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan error, 1)
	go func() {
		done <- s.s.Run(ctx, port.MirrorSelection{All: true}, port.MirrorRunOptions{Watch: true}, func(p port.MirrorPass) {
			if errors.Is(p.Err, port.ErrMirrorExists) {
				cancel()
			}
		})
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not end")
	}
}
