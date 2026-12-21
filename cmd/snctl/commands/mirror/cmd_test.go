// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package mirror_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/altessa-s/snctl/cmd/snctl/commands/clitest"
	"github.com/altessa-s/snctl/cmd/snctl/commands/cliutil"
	"github.com/altessa-s/snctl/cmd/snctl/commands/mirror"
	"github.com/altessa-s/snctl/internal/port"
)

// errBoom is the error that the test doubles return when a test sets one, to check that commands exit with code 1.
var errBoom = errors.New("boom")

// when is the time of every pass the doubles report.
var when = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC) //nolint:gochecknoglobals // a fixed test instant

// mirrors is port.Mirrors in memory: it records what it was asked, and
// answers with what a test set.
type mirrors struct {
	mu      sync.Mutex
	added   port.MirrorSpec
	states  []port.MirrorState
	removed port.MirrorSpec
	sel     port.MirrorSelection
	opts    port.MirrorRunOptions
	passes  []port.MirrorPass
	err     error
	// block makes Run wait for its context, as a watch does.
	block bool
	// started, when set, is closed once Run has recorded its arguments.
	started chan struct{}
}

// Add stores spec in added and returns it with the configured error. It keeps no mirror list.
func (m *mirrors) Add(_ context.Context, spec port.MirrorSpec) (port.MirrorSpec, error) {
	m.added = spec
	return spec, m.err
}

// List returns the states and error set by the test.
func (m *mirrors) List(context.Context) ([]port.MirrorState, error) { return m.states, m.err }

// Remove records a mirror named name with fixed directory /d and folder /F in removed and returns it with the configured error.
func (m *mirrors) Remove(_ context.Context, name string) (port.MirrorSpec, error) {
	m.removed = port.MirrorSpec{Name: name, Dir: "/d", Folder: "/F"}
	return m.removed, m.err
}

// Run records the selection and options, passes each configured pass to on, and returns the configured error. When
// block is set it waits for the context instead, as a watch run does.
func (m *mirrors) Run(ctx context.Context, sel port.MirrorSelection, opts port.MirrorRunOptions, on func(port.MirrorPass)) error {
	m.mu.Lock()
	m.sel, m.opts = sel, opts
	m.mu.Unlock()

	if m.started != nil {
		close(m.started)
	}

	for _, p := range m.passes {
		on(p)
	}

	if m.block {
		<-ctx.Done()
		return nil
	}

	return m.err
}

// service is port.MirrorService in memory.
type service struct {
	info  port.ServiceInfo
	lines []string
	log   *strings.Builder
	err   error
}

// Install returns the service information and error set by the test and installs nothing.
func (s *service) Install(context.Context) (port.ServiceInfo, error) { return s.info, s.err }

// Uninstall returns the service information and error set by the test and removes nothing.
func (s *service) Uninstall(context.Context) (port.ServiceInfo, error) { return s.info, s.err }

// Status returns the service information and error set by the test.
func (s *service) Status(context.Context) (port.ServiceInfo, error) { return s.info, s.err }

// Log passes the last lines of the configured log to on and, with follow, waits for the context to end.
func (s *service) Log(ctx context.Context, lines int, follow bool, on func(string)) error {
	for _, l := range s.lines[max(len(s.lines)-lines, 0):] {
		on(l)
	}

	if follow && s.err == nil {
		<-ctx.Done()
	}

	return s.err
}

// OpenLog returns the test's log buffer with a no-op Close, or the configured error.
func (s *service) OpenLog() (io.WriteCloser, error) {
	if s.err != nil {
		return nil, s.err
	}

	return nopCloser{s.log}, nil
}

// nopCloser turns an io.Writer into an io.WriteCloser whose Close does nothing.
type nopCloser struct{ io.Writer }

// Close does nothing and returns nil.
func (nopCloser) Close() error { return nil }

// run executes the mirror command group with args against the doubles m and s and returns the exit code, output and error.
func run(t *testing.T, m *mirrors, s *service, opts clitest.Options, args ...string) clitest.Result {
	t.Helper()

	svc := cliutil.Services{Mirrors: m, MirrorService: s}

	return clitest.Exec(t, svc, opts, func(env *cliutil.Env) []*cobra.Command { return []*cobra.Command{mirror.New(env)} }, args...)
}

// TestAdd expects mirror add to make the directory absolute, pass --pull-new, --no-delete and the profile to the
// service, print the name and profile, and hint at "mirror run". An existing mirror exits with code 2, a service error
// with code 1, and a missing argument with code 2.
func TestAdd(t *testing.T) {
	t.Parallel()

	m := &mirrors{}

	r := run(t, m, &service{}, clitest.Options{}, "-P", "work", "mirror", "add", "papers", "rel/dir", "/Papers", "--pull-new", "--no-delete")
	if r.Code != 0 || !strings.Contains(r.Out, "name\tpapers\n") || !strings.Contains(r.Out, "profile\twork\n") || !strings.Contains(r.Err, "mirror run papers") {
		t.Fatalf("%+v", r)
	}

	if !filepath.IsAbs(m.added.Dir) || !strings.HasSuffix(m.added.Dir, filepath.Join("rel", "dir")) || !m.added.PullNew || !m.added.NoDelete || m.added.Profile != "work" {
		t.Fatalf("%+v", m.added)
	}

	r = run(t, &mirrors{}, &service{}, clitest.Options{}, "mirror", "add", "papers", "/d", "/Papers", "--json")
	if r.Code != 0 || !strings.Contains(r.Out, `"profile": ""`) {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{err: port.ErrMirrorExists}, &service{}, clitest.Options{}, "mirror", "add", "a", "/d", "/F"); r.Code != cliutil.CodeUsage {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{err: errBoom}, &service{}, clitest.Options{}, "mirror", "add", "a", "/d", "/F"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, &service{}, clitest.Options{}, "mirror", "add", "a"); r.Code != cliutil.CodeUsage {
		t.Fatalf("%+v", r)
	}
}

// TestLs expects mirror ls to print one row per mirror with its counts, last run, and "never run", the stored error or
// a state error, to include the local-change count in JSON, and to exit with code 1 on a service error.
func TestLs(t *testing.T) {
	t.Parallel()

	m := &mirrors{states: []port.MirrorState{
		{Spec: port.MirrorSpec{Name: "a", Dir: "/a", Folder: "/A"}, Tracked: 3, LastPass: when, Pending: 1, LocalChanges: 2},
		{Spec: port.MirrorSpec{Name: "b", Dir: "/b", Folder: "/B", Profile: "work"}},
		{Spec: port.MirrorSpec{Name: "c", Dir: "/c", Folder: "/C"}, LastPass: when, LastError: "it broke"},
		{Spec: port.MirrorSpec{Name: "d", Dir: "/d", Folder: "/D"}, Err: errBoom},
	}}

	r := run(t, m, &service{}, clitest.Options{}, "mirror", "ls")
	for _, want := range []string{"a\t/a\t/A\t(the run's)\t3\t2026-11-10T12:00:00Z\t1\t2\tok", "b\t/b\t/B\twork\t0\t-\t0\t0\tnever run", "it broke", "d\t/d\t/D\t(the run's)\t0\t-\t0\t0\tboom"} {
		if !strings.Contains(r.Out, want) {
			t.Errorf("missing %q in\n%s", want, r.Out)
		}
	}

	r = run(t, m, &service{}, clitest.Options{}, "mirror", "ls", "--json")
	if r.Code != 0 || !strings.Contains(r.Out, `"local_changes": 2`) || !strings.Contains(r.Out, `"error": "boom"`) {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{err: errBoom}, &service{}, clitest.Options{}, "mirror", "ls"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}
}

// TestRm expects mirror rm to pass the name to the service and say that nothing was deleted from the directory or the
// cloud folder, an unknown mirror to exit with code 2, and a service error with code 1.
func TestRm(t *testing.T) {
	t.Parallel()

	m := &mirrors{}

	r := run(t, m, &service{}, clitest.Options{}, "mirror", "rm", "papers")
	if r.Code != 0 || m.removed.Name != "papers" || !strings.Contains(r.Err, "nothing was deleted: /d and the cloud folder /F stay") {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{err: port.ErrNoMirror}, &service{}, clitest.Options{}, "mirror", "rm", "x"); r.Code != cliutil.CodeUsage {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{err: errBoom}, &service{}, clitest.Options{}, "mirror", "rm", "x"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}
}

// A pass prints a line per action, then one that sums the pass up.
func TestRun(t *testing.T) {
	t.Parallel()

	m := &mirrors{passes: []port.MirrorPass{
		{Mirror: "a", Ended: when, Pending: 1, Actions: []port.MirrorAction{
			{Kind: port.MirrorUpload, Path: "New.pdf", Document: "d1"},
			{Kind: port.MirrorDraw, Path: "Paper.pdf", To: "_annotated/Paper.pdf"},
			{Kind: port.MirrorTrash, Path: "Old.pdf", Err: errBoom},
		}},
		{Dir: "/adhoc", Ended: when},
		{Mirror: "c", Ended: when, Err: errBoom},
		{Mirror: "d", Ended: when, DryRun: true, Actions: []port.MirrorAction{{Kind: port.MirrorRemove, Path: "x.pdf"}}},
	}}

	r := run(t, m, &service{}, clitest.Options{}, "mirror", "run", "a", "b", "--dry-run", "--force-delete")
	for _, want := range []string{
		"2026-11-10T12:00:00Z\ta\tupload\tNew.pdf\t-\t-\n",
		"a\tdraw\tPaper.pdf\t_annotated/Paper.pdf\t-\n",
		"a\ttrash\tOld.pdf\t-\tfailed: boom\n",
		"a\tpass\t-\t-\t3 actions; 1 pending\n",
		"/adhoc\tpass\t-\t-\tin step\n",
		"c\tpass\t-\t-\tfailed: boom\n",
		"d\tpass\t-\t-\tdry run: 1 actions\n",
	} {
		if !strings.Contains(r.Out, want) {
			t.Errorf("missing %q in\n%s", want, r.Out)
		}
	}

	if strings.Join(m.sel.Names, " ") != "a b" || !m.opts.DryRun || !m.opts.ForceDelete || m.opts.Watch {
		t.Fatalf("%+v %+v", m.sel, m.opts)
	}

	r = run(t, &mirrors{passes: m.passes[:1]}, &service{}, clitest.Options{}, "mirror", "run", "--all", "--json")
	if r.Code != 0 || !strings.Contains(r.Out, `"action": "upload"`) || !strings.Contains(r.Out, `"document": "d1"`) || !strings.Contains(r.Out, `"pending": 1`) {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{err: errBoom}, &service{}, clitest.Options{}, "mirror", "run", "--all"); r.Code != cliutil.CodeError || !strings.Contains(r.Error.Error(), "mirror run: boom") {
		t.Fatalf("%+v", r)
	}
}

// TestRunSettlingHint expects a pass with a skipped file that is still being written to print a pending count and a
// "run again in a few seconds" hint in the plain and JSON formats.
func TestRunSettlingHint(t *testing.T) {
	m := &mirrors{passes: []port.MirrorPass{{Mirror: "a", Ended: when, Pending: 1, Actions: []port.MirrorAction{
		{Kind: port.MirrorSkip, Path: "new.pdf", Detail: "still being written"},
	}}}}
	for _, format := range []string{"--format=plain", "--json"} {
		r := run(t, m, &service{}, clitest.Options{}, "mirror", "run", "a", format)
		if r.Code != 0 || !strings.Contains(r.Out, "1 pending; still being written; run again in a few seconds") {
			t.Fatal(r)
		}
	}
}

// An ad-hoc mirror asks first, unless --yes or --dry-run.
func TestRunAdHoc(t *testing.T) {
	t.Parallel()

	m := &mirrors{}

	r := run(t, m, &service{}, clitest.Options{}, "mirror", "run", "--dir", "rel", "--folder", "/F", "--pull-new", "--no-delete")
	if r.Code != cliutil.CodeUsage || !strings.Contains(r.Error.Error(), "--yes") {
		t.Fatalf("%+v", r)
	}

	r = run(t, m, &service{}, clitest.Options{}, "-P", "work", "mirror", "run", "--dir", "rel", "--folder", "/F", "--pull-new", "--no-delete", "--yes")
	if r.Code != 0 || m.sel.AdHoc == nil || !filepath.IsAbs(m.sel.AdHoc.Dir) || m.sel.AdHoc.Profile != "work" || !m.sel.AdHoc.PullNew || !m.sel.AdHoc.NoDelete {
		t.Fatalf("%+v %+v", r, m.sel.AdHoc)
	}

	if r = run(t, m, &service{}, clitest.Options{}, "mirror", "run", "--dir", "rel", "--folder", "/F", "--dry-run"); r.Code != 0 {
		t.Fatalf("%+v", r)
	}

	r = run(t, m, &service{}, clitest.Options{Terminal: true, Stdin: "n\n"}, "mirror", "run", "--dir", "rel", "--folder", "/F")
	if !errors.Is(r.Error, cliutil.ErrDeclined) {
		t.Fatalf("%+v", r)
	}
}

// TestRunRefusesFlags expects mirror run to exit with code 2 for no target, a name with --all or --dir, --dir without
// --folder, --pull-new with a name, --service with arguments or --dry-run, --poll without --watch and a negative --debounce.
func TestRunRefusesFlags(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"mirror", "run"},
		{"mirror", "run", "a", "--all"},
		{"mirror", "run", "--dir", "/d"},
		{"mirror", "run", "--dir", "/d", "--folder", "/F", "a"},
		{"mirror", "run", "--pull-new", "a"},
		{"mirror", "run", "--service", "a"},
		{"mirror", "run", "--service", "--dry-run"},
		{"mirror", "run", "a", "--poll", "1s"},
		{"mirror", "run", "a", "--watch", "--debounce", "-1s"},
	} {
		if r := run(t, &mirrors{}, &service{}, clitest.Options{}, args...); r.Code != cliutil.CodeUsage {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

// TestRunWatch pins that a watch runs until it is stopped, which is an interruption, and passes the poll and rescan
// intervals on. The run is stopped once the fake has started it, or after a deadline that fails the test.
func TestRunWatch(t *testing.T) {
	t.Parallel()

	m := &mirrors{block: true, started: make(chan struct{})}
	ctx, cancel := context.WithCancelCause(t.Context())
	errNeverStarted := errors.New("the watch never started")

	go func() {
		select {
		case <-m.started:
			cancel(cliutil.ErrInterrupted)
		case <-time.After(10 * time.Second):
			cancel(errNeverStarted)
		}
	}()

	r := run(t, m, &service{}, clitest.Options{Context: ctx}, "mirror", "run", "--all", "--watch", "--poll", "1s", "--debounce", "0s", "--rescan", "1h")

	m.mu.Lock()
	opts := m.opts
	m.mu.Unlock()

	if errors.Is(context.Cause(ctx), errNeverStarted) {
		t.Fatal(errNeverStarted)
	}

	if r.Code != cliutil.CodeInterrupted || !opts.Watch || opts.Poll != time.Second || opts.Rescan != time.Hour {
		t.Fatalf("%+v %+v", r, opts)
	}
}

// As the service, the run goes into the service's log, as plain lines.
func TestRunAsTheService(t *testing.T) {
	t.Parallel()

	var log strings.Builder

	m := &mirrors{passes: []port.MirrorPass{{Mirror: "a", Ended: when}}}

	r := run(t, m, &service{log: &log}, clitest.Options{OutTerminal: true}, "mirror", "run", "--service")
	if r.Code != 0 || r.Out != "" || !strings.Contains(log.String(), "a\tpass\t-\t-\tin step") || !m.sel.All || !m.opts.Watch {
		t.Fatalf("%+v %q %+v", r, log.String(), m.sel)
	}

	if r = run(t, m, &service{err: errBoom}, clitest.Options{}, "mirror", "run", "--service"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}
}

// TestService expects mirror service install, uninstall and status to print the manager, name and running state, the
// notes on standard error, an empty notes list in JSON, and exit with code 1 on a service error.
func TestService(t *testing.T) {
	t.Parallel()

	s := &service{info: port.ServiceInfo{Manager: "launchd", Name: "io.altessa.snctl.mirror", File: "/p.plist", Installed: true, Running: true,
		Log: "/l/mirror.log", Notes: []string{"a note"}}}
	for _, action := range []string{"install", "uninstall", "status"} {
		r := run(t, &mirrors{}, s, clitest.Options{}, "mirror", "service", action)
		if r.Code != 0 || !strings.Contains(r.Out, "manager\tlaunchd\n") || !strings.Contains(r.Out, "running\ttrue\n") || !strings.Contains(r.Err, "a note") {
			t.Fatalf("%s: %+v", action, r)
		}
	}

	r := run(t, &mirrors{}, &service{}, clitest.Options{}, "mirror", "service", "status", "--json")
	if r.Code != 0 || !strings.Contains(r.Out, `"notes": []`) {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, &service{err: errBoom}, clitest.Options{}, "mirror", "service", "install"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}
}

// TestLogs expects mirror service logs to print the last N lines, JSON with a lines list, -n 0 to be a usage error, and
// with -f to print the tail and exit with the interrupt code once the context is cancelled.
func TestLogs(t *testing.T) {
	t.Parallel()

	s := &service{lines: []string{"one", "two", "three"}}

	r := run(t, &mirrors{}, s, clitest.Options{}, "mirror", "service", "logs", "-n", "2")
	if r.Code != 0 || r.Out != "two\nthree\n" {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, s, clitest.Options{}, "mirror", "service", "logs", "--json"); !strings.Contains(r.Out, `"lines": [`) {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, &service{}, clitest.Options{}, "mirror", "service", "logs", "--json"); !strings.Contains(r.Out, `"lines": []`) {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, s, clitest.Options{}, "mirror", "service", "logs", "-n", "0"); r.Code != cliutil.CodeUsage {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, &service{err: errBoom}, clitest.Options{}, "mirror", "service", "logs"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}

	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cliutil.ErrInterrupted)

	r = run(t, &mirrors{}, s, clitest.Options{Context: ctx}, "mirror", "service", "logs", "-f", "-n", "1")
	if r.Code != cliutil.CodeInterrupted || r.Out != "three\n" {
		t.Fatalf("%+v", r)
	}

	if r = run(t, &mirrors{}, &service{err: errBoom}, clitest.Options{}, "mirror", "service", "logs", "-f"); r.Code != cliutil.CodeError {
		t.Fatalf("%+v", r)
	}
}

// Without the services the build lacks, the commands say so.
func TestNoService(t *testing.T) {
	t.Parallel()

	r := clitest.Exec(t, cliutil.Services{}, clitest.Options{}, func(env *cliutil.Env) []*cobra.Command { return []*cobra.Command{mirror.New(env)} },
		"mirror", "ls")
	if !errors.Is(r.Error, cliutil.ErrNoService) {
		t.Fatalf("%+v", r)
	}

	r = clitest.Exec(t, cliutil.Services{}, clitest.Options{}, func(env *cliutil.Env) []*cobra.Command { return []*cobra.Command{mirror.New(env)} },
		"mirror", "service", "status")
	if !errors.Is(r.Error, cliutil.ErrNoService) {
		t.Fatalf("%+v", r)
	}
}

// TestRunAnnouncesCurrentNotebookText expects a pass that added text to three notebooks to print that on standard error
// and keep it out of the JSON output.
func TestRunAnnouncesCurrentNotebookText(t *testing.T) {
	m := &mirrors{passes: []port.MirrorPass{{Mirror: "a", TextAdded: 3}}}

	r := run(t, m, &service{}, clitest.Options{}, "mirror", "run", "a", "--json")
	if r.Code != 0 || !strings.Contains(r.Err, "Added recognized text to 3 current notebooks") || strings.Contains(r.Out, "Added recognized text") {
		t.Fatalf("%+v", r)
	}
}
