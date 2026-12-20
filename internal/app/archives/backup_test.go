// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package archives

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/adapter/localfs"
	"github.com/altessa-s/snctl/internal/port"
)

// backupCloud is a Files fake that serves seeded entries and file bodies, and can fail List, Stat and Download.
type backupCloud struct {
	port.Files
	entries                       []port.Entry
	data                          map[string]string
	listErr, statErr, downloadErr error
}

// List returns the seeded entries, or listErr.
func (c *backupCloud) List(context.Context, string, bool) ([]port.Entry, error) {
	return c.entries, c.listErr
}

// Stat returns the seeded entry whose path is name, ErrNotFound when none matches, or statErr.
func (c *backupCloud) Stat(_ context.Context, name string) (port.Entry, error) {
	if c.statErr != nil {
		return port.Entry{}, c.statErr
	}

	for _, e := range c.entries {
		if e.Path == strings.Trim(name, "/") {
			return e, nil
		}
	}

	return port.Entry{}, port.ErrNotFound
}

// Download stages the seeded body of e in a local temporary file and returns its path, or downloadErr.
func (c *backupCloud) Download(_ context.Context, e port.Entry, _ port.Progress) (string, error) {
	if c.downloadErr != nil {
		return "", c.downloadErr
	}

	return localfs.Files{}.Stage(strings.NewReader(c.data[e.ID]))
}

// seed adds a file entry with the real size and MD5 of data and stores data for the Download fake.
func (c *backupCloud) seed(id, name, data string) {
	size := int64(len(data))
	hash := md5.Sum([]byte(data))
	c.entries = append(c.entries, port.Entry{ID: id, Name: path.Base(name), Path: name, Size: &size, Hash: hex.EncodeToString(hash[:])})
	c.data[id] = data
}

// backupUpload is an upload fake that records the restore work it receives, checks its local files exist, and
// returns err.
type backupUpload struct {
	called int
	work   []port.RestoreFile
	err    error
}

// RestoreFiles counts the call, copies work, and returns an empty report with u.err.
func (u *backupUpload) RestoreFiles(_ context.Context, work []port.RestoreFile, _ port.UploadOptions) (port.TransferReport, error) {
	u.called++

	u.work = append([]port.RestoreFile{}, work...)
	for _, f := range work {
		if _, err := os.ReadFile(f.Local); err != nil {
			return port.TransferReport{}, err
		}
	}

	return port.TransferReport{Items: []port.TransferItem{}}, u.err
}

// setup returns a backup Service over a fake cloud with two notes in two folders and a fresh backup directory under
// t.TempDir.
func setup(t *testing.T) (Service, *backupCloud, string) {
	t.Helper()

	c := &backupCloud{data: map[string]string{}}
	c.seed("1", "NOTE/Note/A/a.note", "alpha")
	c.seed("2", "NOTE/Note/B/b.note", "beta")
	c.entries = append(c.entries, port.Entry{ID: "a", Name: "A", Path: "NOTE/Note/A", Folder: true}, port.Entry{ID: "b", Name: "B", Path: "NOTE/Note/B", Folder: true})

	return Service{Cloud: c, Local: localfs.Files{}, Upload: &backupUpload{}, Profile: "default", Endpoint: "http://cloud.invalid", Now: func() time.Time { return time.Unix(1700000000, 0) }}, c, filepath.Join(t.TempDir(), "backup")
}

// load reads the manifest in dir and checks every listed stored file, failing the test on any error.
func load(t *testing.T, dir string) port.BackupManifest {
	t.Helper()

	r, err := (localfs.Files{}).OpenBackup(t.Context(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	m, err := readManifest(r)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range m.Files {
		if err := verify(t.Context(), r, e); err != nil {
			t.Fatal(err)
		}
	}

	return m
}

// TestBackupGenerations runs repeated backups and pins that unchanged and renamed files are skipped, that an
// interrupted run does not publish a manifest, that a changed file replaces its old copy, and that narrowing the scope
// with Rescope moves files outside it to removed/.
func TestBackupGenerations(t *testing.T) {
	s, c, dir := setup(t)

	var updates int

	o := port.BackupOptions{Jobs: 1, Progress: func(port.SyncProgress) { updates++ }}

	r, err := s.Backup(t.Context(), dir, "/", o)
	if err != nil || r.Written != 2 || updates != 2 {
		t.Fatal(r, err, updates)
	}

	first := load(t, dir)

	r, err = s.Backup(t.Context(), dir, "/", o)
	if err != nil || r.Skipped != 2 {
		t.Fatal(r, err)
	}

	c.entries[0].Path = "NOTE/Note/B/renamed.note"
	c.entries[0].Name = "renamed.note"

	r, err = s.Backup(t.Context(), dir, "/", o)
	if err != nil || r.Skipped != 2 {
		t.Fatal(r, err)
	}

	c.data["1"] = "ALPHA"
	h := md5.Sum([]byte("ALPHA"))
	c.entries[0].Hash = hex.EncodeToString(h[:])
	ctx, cancel := context.WithCancel(t.Context())

	o.Progress = func(port.SyncProgress) { cancel() }
	if _, err = s.Backup(ctx, dir, "/", o); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	current := load(t, dir)
	if current.Files[1].MD5 != first.Files[0].MD5 {
		t.Fatal("interrupted run published", current)
	}

	o.Progress = nil

	r, err = s.Backup(t.Context(), dir, "/", o)
	if err != nil || r.Written != 1 || r.Skipped != 1 {
		t.Fatal(r, err)
	}

	if _, err := os.Stat(filepath.Join(dir, first.Files[0].Stored)); !os.IsNotExist(err) {
		t.Fatal("obsolete generation retained", err)
	}

	r, err = s.Backup(t.Context(), dir, "/NOTE/Note/A", port.BackupOptions{Rescope: true, Prune: true})
	if err != nil || r.Moved != 2 || r.Outside != 2 || r.Pruned != 0 {
		t.Fatal(r, err)
	}

	load(t, dir)
}

// TestBackupInvalidInputs makes one input invalid in turn (jobs, All, directory, manifest, profile, endpoint, scope,
// cloud errors, id, hash, size, duplicates, extension, download, wrong bytes) and pins that Backup returns an error.
func TestBackupInvalidInputs(t *testing.T) {
	for _, scenario := range []string{"jobs", "all", "open", "manifest", "profile", "endpoint", "scope", "list", "stat", "id", "hash", "size", "duplicate", "extension", "download", "bytes"} {
		t.Run(scenario, func(t *testing.T) {
			s, c, dir := setup(t)
			o := port.BackupOptions{}
			query := "/"

			switch scenario {
			case "jobs":
				o.Jobs = -1
			case "all":
				o.All = true
			case "open":
				if err := os.WriteFile(dir, []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
			case "manifest":
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(filepath.Join(dir, manifestName), []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			case "profile", "endpoint", "scope":
				if _, err := s.Backup(t.Context(), dir, "/", o); err != nil {
					t.Fatal(err)
				}

				if scenario == "profile" {
					s.Profile = "work"
				}

				if scenario == "endpoint" {
					s.Endpoint = "http://other.invalid"
				}

				if scenario == "scope" {
					query = "/NOTE/Note/A"
				}
			case "list":
				c.listErr = io.ErrUnexpectedEOF
			case "stat":
				query = "missing"
				c.statErr = io.ErrUnexpectedEOF
			case "id":
				c.entries[0].ID = "../bad"
			case "hash":
				c.entries[0].Hash = "bad"
			case "size":
				c.entries[0].Size = nil
			case "duplicate":
				c.entries = append(c.entries, c.entries[0])
			case "extension":
				c.entries[0].Name = "x.bad:ext"
			case "download":
				c.downloadErr = io.ErrUnexpectedEOF
			case "bytes":
				c.data["1"] = "bad"
			}

			if _, err := s.Backup(t.Context(), dir, query, o); err == nil {
				t.Fatal("accepted", scenario)
			}
		})
	}
}

// TestRestoreValidation pins that Restore accepts a good backup, and refuses a missing directory or manifest, a bad
// version, profile, path, stored name, hash or duplicate, a missing or damaged body, and an uploader error, without
// uploading a damaged body.
func TestRestoreValidation(t *testing.T) {
	for _, scenario := range []string{"good", "open", "missing", "empty", "manifest", "version", "profile", "path", "stored", "hash", "duplicate", "missing-body", "damaged-body", "uploader"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, dir := setup(t)
			if scenario == "open" {
				if _, err := s.Restore(t.Context(), dir, "", port.UploadOptions{}); err == nil {
					t.Fatal("missing directory")
				}

				return
			}

			if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
				t.Fatal(err)
			}

			m := load(t, dir)

			switch scenario {
			case "missing":
				if err := os.Remove(filepath.Join(dir, manifestName)); err != nil {
					t.Fatal(err)
				}
			case "manifest":
				if err := os.WriteFile(filepath.Join(dir, manifestName), []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing-body":
				if err := os.Remove(filepath.Join(dir, m.Files[0].Stored)); err != nil {
					t.Fatal(err)
				}
			case "damaged-body":
				if err := os.WriteFile(filepath.Join(dir, m.Files[0].Stored), []byte("ALPHA"), 0600); err != nil {
					t.Fatal(err)
				}
			case "uploader":
				s.Upload.(*backupUpload).err = io.ErrClosedPipe
			default:
				switch scenario {
				case "empty":
					m.Files = nil
				case "version":
					m.Version = 2
				case "profile":
					m.Profile = ""
				case "path":
					m.Files[0].Path = "../outside.note"
				case "stored":
					m.Files[0].Stored = "../outside.note"
				case "hash":
					m.Files[0].MD5 = "bad"
				case "duplicate":
					m.Files = append(m.Files, m.Files[0])
				}

				data, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(filepath.Join(dir, manifestName), data, 0600); err != nil {
					t.Fatal(err)
				}
			}

			_, err := s.Restore(t.Context(), dir, "NOTE/Note/New", port.UploadOptions{DryRun: true})
			if scenario == "good" {
				if err != nil {
					t.Fatal(err)
				}

				u := s.Upload.(*backupUpload)
				if u.called != 1 || len(u.work) != 2 || u.work[0].Path != "/NOTE/Note/New/NOTE/Note/A/a.note" {
					t.Fatal(u)
				}

				for _, f := range u.work {
					if _, err := os.Stat(f.Local); !os.IsNotExist(err) {
						t.Fatal("staging retained", err)
					}
				}
			} else if err == nil {
				t.Fatal("accepted", scenario)
			} else if scenario == "damaged-body" {
				if want := m.Files[0].Path + ": backup size or MD5 mismatch"; err.Error() != want {
					t.Errorf("got %q, want %q", err, want)
				}

				if s.Upload.(*backupUpload).called != 0 {
					t.Fatal("submitted damaged backup for upload")
				}
			}
		})
	}
}

// TestRestoreDestinations pins the cloud path restore chooses for the original location, a folder, a subfolder, the
// whole library and a single file, and that restorePath rejects a scope that is not canonical or does not contain the
// file.
func TestRestoreDestinations(t *testing.T) {
	for _, tc := range []struct {
		name, scope, to, want string
	}{
		{"original", "NOTE/Note/A", "", "/NOTE/Note/A/a.note"},
		{"folder", "NOTE/Note/A", "NOTE/Note/R", "/NOTE/Note/R/a.note"},
		{"subfolder", "NOTE/Note", "NOTE/Note/R", "/NOTE/Note/R/A/a.note"},
		{"library", "/", "NOTE/Note/R", "/NOTE/Note/R/NOTE/Note/A/a.note"},
		{"file", "NOTE/Note/A/a.note", "NOTE/Note/R", "/NOTE/Note/R/a.note"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, c, dir := setup(t)
			c.entries = append(c.entries, port.Entry{ID: "notes", Name: "Note", Path: "NOTE/Note", Folder: true})

			if _, err := s.Backup(t.Context(), dir, tc.scope, port.BackupOptions{}); err != nil {
				t.Fatal(err)
			}

			m := load(t, dir)
			if _, err := s.Restore(t.Context(), dir, tc.to, port.UploadOptions{DryRun: true}); err != nil {
				t.Fatal(err)
			}

			u := s.Upload.(*backupUpload)
			if u.work[0].Path != tc.want || u.work[0].Display != filepath.Join(dir, m.Files[0].Stored) {
				t.Fatalf("restore input = %+v, want %s", u.work[0], tc.want)
			}
		})
	}

	for _, scope := range []string{"NOTE/Note/A", "/NOTE/Note/A/", "/NOTE/Note/Other"} {
		if _, err := restorePath(scope, "NOTE/Note/A/a.note", "NOTE/Note/R"); err == nil {
			t.Fatalf("accepted invalid scope %q", scope)
		}
	}
}

// TestBrokenStoredFileIsRepaired pins that a stored file damaged on disk is written again by the next backup while
// the intact file is skipped.
func TestBrokenStoredFileIsRepaired(t *testing.T) {
	s, _, dir := setup(t)
	if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
		t.Fatal(err)
	}

	m := load(t, dir)
	if err := os.WriteFile(filepath.Join(dir, m.Files[0].Stored), []byte("ALPHA"), 0600); err != nil {
		t.Fatal(err)
	}

	r, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{})
	if err != nil || r.Written != 1 || r.Skipped != 1 {
		t.Fatal(r, err)
	}

	load(t, dir)
}

// brokenBackupLocal wraps BackupLocal and fails Open or Stage with the scripted error.
type brokenBackupLocal struct {
	port.BackupLocal
	openErr, stageErr error
}

// Open returns openErr when it is set, and otherwise opens the file.
func (l brokenBackupLocal) Open(name string) (io.ReadCloser, error) {
	if l.openErr != nil {
		return nil, l.openErr
	}

	return l.BackupLocal.Open(name)
}

// Stage returns stageErr when it is set, and otherwise stages the reader.
func (l brokenBackupLocal) Stage(r io.Reader) (string, error) {
	if l.stageErr != nil {
		return "failed-stage", l.stageErr
	}

	return l.BackupLocal.Stage(r)
}

// TestBackupLocalFailures pins that an Open error aborts a backup, a Stage error aborts a restore, and a canceled
// contextReader returns the context error.
func TestBackupLocalFailures(t *testing.T) {
	s, _, dir := setup(t)

	s.Local = brokenBackupLocal{BackupLocal: s.Local, openErr: io.ErrClosedPipe}
	if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}

	s.Local = localfs.Files{}
	if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
		t.Fatal(err)
	}

	s.Local = brokenBackupLocal{BackupLocal: s.Local, stageErr: io.ErrClosedPipe}
	if _, err := s.Restore(t.Context(), dir, "", port.UploadOptions{}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	b := make([]byte, 1)
	if _, err := (contextReader{ctx, strings.NewReader("a")}).Read(b); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// TestRemovedStorageFailures backs up, drops one file from the cloud and then damages its stored copy (missing, a
// directory, a symlink, wrong bytes), blocks removed/ with a plain file, or injects manifest-write and delete
// failures. It pins that Backup returns an error in each case except a missing stored file.
func TestRemovedStorageFailures(t *testing.T) {
	for _, scenario := range []string{"missing", "directory", "link", "removed-file", "damaged", "manifest-write", "cleanup"} {
		t.Run(scenario, func(t *testing.T) {
			s, c, dir := setup(t)
			if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
				t.Fatal(err)
			}

			m := load(t, dir)
			file := filepath.Join(dir, m.Files[0].Stored)
			c.entries = c.entries[1:]

			switch scenario {
			case "missing":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}

				if err := os.Mkdir(file, 0700); err != nil {
					t.Fatal(err)
				}
			case "link":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}

				if err := os.Symlink(filepath.Join(t.TempDir(), "outside"), file); err != nil {
					t.Fatal(err)
				}
			case "removed-file":
				if err := os.WriteFile(filepath.Join(dir, "removed"), []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
			case "damaged":
				if err := os.WriteFile(file, []byte("ALPHA"), 0600); err != nil {
					t.Fatal(err)
				}
			case "manifest-write":
				s.Local = injectStorage{BackupLocal: s.Local, produce: manifestName}
			case "cleanup":
				s.Local = injectStorage{BackupLocal: s.Local, remove: true}
			}

			_, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{})
			if scenario == "missing" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil {
				t.Fatal("accepted", scenario)
			}
		})
	}
}

// injectStorage wraps BackupLocal so that the directory it opens fails a Produce of one name, fails every Remove, or
// counts Open calls.
type injectStorage struct {
	port.BackupLocal
	opens   map[string]int
	produce string
	remove  bool
}

// OpenBackup opens the backup directory and wraps it in injectedRoot with the same settings.
func (l injectStorage) OpenBackup(ctx context.Context, name string, create bool) (port.BackupDirectory, error) {
	root, err := l.BackupLocal.OpenBackup(ctx, name, create)
	if err != nil {
		return nil, err
	}

	return injectedRoot{BackupDirectory: root, produce: l.produce, remove: l.remove, opens: l.opens}, nil
}

// injectedRoot wraps a BackupDirectory to fail Produce for one name, fail Remove, and count Open calls per name.
type injectedRoot struct {
	port.BackupDirectory
	opens   map[string]int
	produce string
	remove  bool
}

// Open counts the call for name and opens the file.
func (r injectedRoot) Open(name string) (io.ReadCloser, error) {
	if r.opens != nil {
		r.opens[name]++
	}

	return r.BackupDirectory.Open(name)
}

// Produce fails with ErrClosedPipe for the name set in produce, and otherwise produces the file.
func (r injectedRoot) Produce(ctx context.Context, name string, write func(io.Writer) error) error {
	if name == r.produce {
		return io.ErrClosedPipe
	}

	return r.BackupDirectory.Produce(ctx, name, write)
}

// Remove fails with ErrClosedPipe when remove is set, and otherwise removes the file.
func (r injectedRoot) Remove(name string) error {
	if r.remove {
		return io.ErrClosedPipe
	}

	return r.BackupDirectory.Remove(name)
}

// TestStagingVerifiesConsumedBytes pins that verifiedReader fails on a body of the wrong content, too short or too
// long, even though the size check before opening passed.
func TestStagingVerifiesConsumedBytes(t *testing.T) {
	s, _, dir := setup(t)
	if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
		t.Fatal(err)
	}

	m := load(t, dir)

	ctx := t.Context()
	for _, data := range []string{"wrong", "short", "too long"} {
		r := &verifiedReader{contextReader: contextReader{ctx, strings.NewReader(data)}, entry: m.Files[0], digest: md5.New()}
		if _, err := io.ReadAll(r); err == nil {
			t.Fatal("staged changed bytes accepted", data)
		}
	}
}

// TestRestoreRefusesNoncanonicalManifestPaths edits the manifest to a path with .., a double slash or another
// folder, and pins that Restore returns an error and never calls the uploader.
func TestRestoreRefusesNoncanonicalManifestPaths(t *testing.T) {
	for _, recorded := range []string{"NOTE/Note/A/../B/a.note", "NOTE/Note/A/sub/../a.note", "NOTE/Note/A//a.note", "NOTE/Note/B/a.note"} {
		t.Run(recorded, func(t *testing.T) {
			s, _, dir := setup(t)
			if _, err := s.Backup(t.Context(), dir, "/NOTE/Note/A", port.BackupOptions{}); err != nil {
				t.Fatal(err)
			}

			m := load(t, dir)
			m.Files[0].Path = recorded

			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}

			if err = os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err = s.Restore(t.Context(), dir, "NOTE/Note/R", port.UploadOptions{}); err == nil {
				t.Fatal("accepted damaged manifest")
			}

			if s.Upload.(*backupUpload).called != 0 {
				t.Fatal("upload called")
			}
		})
	}
}

// TestBackupRejectsUnreadableGeneration pins that a backup whose entry has a non-canonical path or a name that does
// not match its path is rejected and leaves the previous manifest unchanged.
func TestBackupRejectsUnreadableGeneration(t *testing.T) {
	for _, tc := range []struct{ name, recorded string }{
		{"a.note", "NOTE//a.note"},
		{"other.note", "NOTE/a.note"},
	} {
		s, c, dir := setup(t)
		if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
			t.Fatal(err)
		}

		c.entries[0].Name, c.entries[0].Path = tc.name, tc.recorded
		if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err == nil {
			t.Errorf("published an unrestorable entry %+v", tc)
			continue
		}

		if got := load(t, dir); got.Files[0].Path != "NOTE/Note/A/a.note" {
			t.Fatalf("previous manifest changed: %+v", got)
		}
	}
}

// TestBackupRejectsByteCountOverflow pins that a size of MaxInt64 makes Backup fail with a byte count error while
// planning.
func TestBackupRejectsByteCountOverflow(t *testing.T) {
	s, c, dir := setup(t)
	c.entries[0].Size = new(int64(math.MaxInt64))

	_, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{})
	if err == nil || !strings.Contains(err.Error(), "byte count") {
		t.Fatalf("expected overflow during planning, got %v", err)
	}
}

// TestRestoreReadsEachBodyOnce pins that a dry-run restore opens every stored body exactly once.
func TestRestoreReadsEachBodyOnce(t *testing.T) {
	s, _, dir := setup(t)
	if _, err := s.Backup(t.Context(), dir, "/", port.BackupOptions{}); err != nil {
		t.Fatal(err)
	}

	m := load(t, dir)
	opens := make(map[string]int)

	s.Local = injectStorage{BackupLocal: s.Local, opens: opens}
	if _, err := s.Restore(t.Context(), dir, "", port.UploadOptions{DryRun: true}); err != nil {
		t.Fatal(err)
	}

	for _, e := range m.Files {
		if got := opens[e.Stored]; got != 1 {
			t.Errorf("opened %s %d times, want once", e.Stored, got)
		}
	}
}
