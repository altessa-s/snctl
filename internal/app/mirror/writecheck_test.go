// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license in the LICENSE file.

package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altessa-s/snctl/internal/port"
)

// warningLibrary wraps a library and adds the errors in mkdir and move to the results of Mkdir and Move, after the
// real call has succeeded. It simulates a write whose verification warned.
type warningLibrary struct {
	port.Library
	mkdir, move error
}

// Mkdir performs the call and joins the configured mkdir error to its result.
func (l warningLibrary) Mkdir(ctx context.Context, p string, parents bool, opts ...port.ChangeOptions) (port.Entry, error) {
	e, err := l.Library.Mkdir(ctx, p, parents, opts...)
	return e, errors.Join(err, l.mkdir)
}

// Move performs the call and joins the configured move error to its result.
func (l warningLibrary) Move(ctx context.Context, from, to string) error {
	return errors.Join(l.Library.Move(ctx, from, to), l.move)
}

// warningUpload wraps an uploader and joins port.ErrWriteVerification to the result of every upload, which has
// already been stored.
type warningUpload struct{ port.BackupUploader }

// RestoreFiles performs the upload and joins port.ErrWriteVerification to its result.
func (u warningUpload) RestoreFiles(ctx context.Context, f []port.RestoreFile, o port.UploadOptions) (port.TransferReport, error) {
	r, err := u.BackupUploader.RestoreFiles(ctx, f, o)
	return r, errors.Join(err, port.ErrWriteVerification)
}

// TestAppliedVerificationWarnings pins that when a folder creation, a move or an upload has been applied and only its
// verification warned, the pass reports a warning, has no failed action or pending work, and the journal records the
// new state.
func TestAppliedVerificationWarnings(t *testing.T) {
	for _, scenario := range []string{"mkdir-root", "mkdir-move", "move", "upload"} {
		t.Run(scenario, func(t *testing.T) {
			f := setup(t)
			if scenario == "mkdir-root" {
				f.spec.Folder += "/new"
			}

			if scenario == "mkdir-move" || scenario == "move" {
				f.write("old.pdf", "same")
				f.pass(port.MirrorRunOptions{})

				if err := os.Rename(filepath.Join(f.dir, "old.pdf"), filepath.Join(f.dir, "new.pdf")); err != nil {
					t.Fatal(err)
				}
			} else {
				f.write("new.pdf", "same")
			}

			f.write("z.pdf", "continue")

			lib := warningLibrary{Library: f.e.library}
			if scenario == "move" {
				lib.move = port.ErrWriteVerification
			} else if strings.HasPrefix(scenario, "mkdir") {
				lib.mkdir = port.ErrWriteVerification
			}

			f.e.library = lib
			if scenario == "upload" {
				f.e.upload = warningUpload{f.e.upload}
			}

			p := f.pass(port.MirrorRunOptions{})
			if p.Pending != 0 {
				t.Fatal(p)
			}

			warnings := 0
			for _, a := range p.Actions {
				warnings += len(a.Warnings)
				if a.Kind == port.MirrorWarning {
					warnings++
				}

				if a.Err != nil {
					t.Fatal(a)
				}
			}

			if warnings == 0 {
				t.Fatal("lost warning", p)
			}

			root, err := f.e.disk.OpenMirror(t.Context(), f.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()

			j, err := readJournal(root)
			if err != nil {
				t.Fatal(err)
			}

			if len(j.Items) != 2 {
				t.Fatal(j, p)
			}

			for _, en := range j.Items {
				if en.Recover || en.Path == "old.pdf" {
					t.Fatal(en)
				}
			}
		})
	}
}

// TestVerificationWarningPreservesOtherFailures pins that applied turns ErrWriteVerification into a warning but
// returns the other errors that are joined to it, such as errBoom and context.Canceled.
func TestVerificationWarningPreservesOtherFailures(t *testing.T) {
	r := &run{}
	a := port.MirrorAction{}

	err := r.applied(errors.Join(errBoom, port.ErrWriteVerification), &a)
	if !errors.Is(err, errBoom) || len(a.Warnings) != 1 {
		t.Fatal(err, a)
	}

	err = r.applied(errors.Join(context.Canceled, port.ErrWriteVerification), &a)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// changedRemove wraps a library and runs the before function just ahead of each Remove, so a test can change the
// cloud entry at that moment.
type changedRemove struct {
	port.Library
	before func()
}

// Remove runs the before function, then forwards the call, which lets the real library see the changed hash.
func (l changedRemove) Remove(ctx context.Context, e port.Entry, permanent bool) error {
	l.before()
	return l.Library.Remove(ctx, e, permanent)
}

// TestTrashReportsChangedHash pins that when the cloud file is edited just before it is trashed, the pass returns
// ErrConflict, trashes nothing, and reports that the source changed and the next pass will plan again.
func TestTrashReportsChangedHash(t *testing.T) {
	f := setup(t)
	f.write("a.pdf", "initial")
	f.write("keep.pdf", "keep")
	f.pass(port.MirrorRunOptions{})

	if err := os.Remove(filepath.Join(f.dir, "a.pdf")); err != nil {
		t.Fatal(err)
	}

	f.e.library = changedRemove{Library: f.e.library, before: func() { f.remoteChange("a.pdf", "tablet edit") }}

	p, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{})
	if !errors.Is(err, port.ErrConflict) {
		t.Fatal(err, p)
	}

	for _, a := range p.Actions {
		if a.Kind == port.MirrorTrash {
			if !strings.Contains(a.Detail, "hash") || !strings.Contains(a.Detail, "next pass will re-plan") || !strings.Contains(a.Detail, "source changed") {
				t.Fatal(a)
			}

			if len(f.c.trash) != 0 {
				t.Fatal("deleted changed cloud original")
			}

			return
		}
	}

	t.Fatal("missing trash conflict", p)
}

// TestAppliedWrappedVerificationFailures pins that a verification warning wrapped together with another cause, such
// as a busy cloud, a lost session or a cancellation, is not treated as a plain warning: applied keeps the cause in
// the run failure, and verificationOnly is false for it.
func TestAppliedWrappedVerificationFailures(t *testing.T) {
	for _, cause := range []error{errBoom, port.ErrBusy, port.ErrSession, context.Canceled} {
		t.Run(cause.Error(), func(t *testing.T) {
			r := &run{}
			a := port.MirrorAction{}

			err := fmt.Errorf("write happened; cannot verify destinations: %w; no rollback", errors.Join(port.ErrWriteVerification, cause))
			if got := r.applied(err, &a); got != nil || !errors.Is(r.failure, cause) || len(a.Warnings) != 0 {
				t.Fatal(got, r.failure, a)
			}

			wrapped := fmt.Errorf("outer: %w", errors.Join(fmt.Errorf("twins: %w", port.ErrWriteVerification), cause))
			if verificationOnly(wrapped) {
				t.Fatal("classified failed listing as pure verification")
			}
		})
	}

	if !verificationOnly(fmt.Errorf("twins: %w", port.ErrWriteVerification)) {
		t.Fatal("lost pure twin warning")
	}
}

// failedVerificationUpload wraps an uploader and joins to each result an error that wraps both
// port.ErrWriteVerification and a cause, as if the listing used to verify the upload failed.
type failedVerificationUpload struct {
	port.BackupUploader
	cause error
}

// RestoreFiles performs the upload and joins the verification failure to its result.
func (u failedVerificationUpload) RestoreFiles(ctx context.Context, f []port.RestoreFile, o port.UploadOptions) (port.TransferReport, error) {
	r, err := u.BackupUploader.RestoreFiles(ctx, f, o)
	return r, errors.Join(err, fmt.Errorf("write happened; verification listing failed: %w", errors.Join(port.ErrWriteVerification, u.cause)))
}

// TestFailedVerificationRecordsAppliedUpload pins that when the verification of an upload fails with a cause, the
// pass returns that error, yet the journal records the uploaded file and no pending recovery.
func TestFailedVerificationRecordsAppliedUpload(t *testing.T) {
	for _, cause := range []error{errBoom, port.ErrBusy} {
		t.Run(cause.Error(), func(t *testing.T) {
			f := setup(t)
			f.write("new.pdf", "uploaded")
			f.e.upload = failedVerificationUpload{BackupUploader: f.e.upload, cause: cause}

			p, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{})
			if !errors.Is(err, cause) || p.Pending != 0 {
				t.Fatal(err, p)
			}

			root, err := f.e.disk.OpenMirror(t.Context(), f.dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()

			j, err := readJournal(root)
			if err != nil || len(j.Items) != 1 || j.LastError == "" {
				t.Fatal(j, err)
			}

			for id, en := range j.Items {
				if en.Path != "new.pdf" || en.Recover || f.c.data[id] != "uploaded" {
					t.Fatal(id, en)
				}
			}
		})
	}
}
