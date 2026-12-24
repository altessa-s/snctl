// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license in the LICENSE file.

package mirror

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altessa-s/snctl/internal/domain"
	"github.com/altessa-s/snctl/internal/port"
)

// failDownloadOnce wraps a cloud double and fails its first Download with errBoom. Later downloads go through.
type failDownloadOnce struct {
	port.Files
	failed bool
}

// Download returns errBoom on the first call and forwards every later call.
func (c *failDownloadOnce) Download(ctx context.Context, e port.Entry, p port.Progress) (string, error) {
	if !c.failed {
		c.failed = true
		return "", errBoom
	}

	return c.Files.Download(ctx, e, p)
}

// failedOriginalMove wraps a mirror directory and fails every move whose source is Report.pdf, as if the local rename
// of the original were refused.
type failedOriginalMove struct{ port.MirrorDirectory }

// Move returns errBoom when from is Report.pdf and forwards any other move.
func (r failedOriginalMove) Move(from, to string) error {
	if from == "Report.pdf" {
		return errBoom
	}

	return r.MirrorDirectory.Move(from, to)
}

// savedJournal decodes the journal file that the last pass wrote in the fixture's directory.
func savedJournal(t *testing.T, f *fixture) journal {
	t.Helper()

	var j journal
	if err := json.Unmarshal([]byte(f.read(domain.MirrorJournalName)), &j); err != nil {
		t.Fatal(err)
	}

	return j
}

// TestDrawingDefersUnreconciledDocument pins that when the original of a document with a .mark sidecar fails to
// download, fails to rename locally, is edited locally, or is still being written, the pass does not draw it and
// leaves its journal markers alone. A later pass reconciles the original and draws.
func TestDrawingDefersUnreconciledDocument(t *testing.T) {
	for _, scenario := range []string{"download", "download-local-edit", "still-writing", "move"} {
		t.Run(scenario, func(t *testing.T) {
			f, n, doc, mark := overlayFixture(t)
			f.pass(port.MirrorRunOptions{})
			before := savedJournal(t, f).Items[doc.ID]
			disk := f.e.disk
			want := port.MirrorDownload

			if scenario == "move" {
				if err := f.c.Move(t.Context(), doc, "DOCUMENT/Document/Papers/Renamed.pdf"); err != nil {
					t.Fatal(err)
				}

				if err := f.c.Move(t.Context(), mark, "DOCUMENT/Document/Papers/Renamed.pdf.mark"); err != nil {
					t.Fatal(err)
				}

				f.e.disk = faultDisk{MirrorDisk: disk, root: func(r port.MirrorDirectory) port.MirrorDirectory { return failedOriginalMove{MirrorDirectory: r} }}
				want = port.MirrorMoveLocal
			} else {
				f.remoteChange("Report.pdf", "new cloud version")

				if scenario == "still-writing" {
					f.write("Report.pdf", "local edit")

					if err := os.Chtimes(filepath.Join(f.dir, "Report.pdf"), now, now); err != nil {
						t.Fatal(err)
					}

					want = port.MirrorConflict
				} else {
					f.e.cloud = &failDownloadOnce{Files: f.c}
				}
			}

			p, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{})
			if scenario != "still-writing" && !errors.Is(err, errBoom) {
				t.Fatal(p, err)
			}

			if has(p, port.MirrorDraw) || n.calls != 1 {
				t.Error("drew an unreconciled document", p, n.calls)
			}

			after := savedJournal(t, f).Items[doc.ID]
			if before.Record != after.Record || before.CloudPath != after.CloudPath {
				t.Error("drawing changed reconciliation markers", before, after)
			}

			f.e.cloud, f.e.disk = f.c, disk
			if scenario == "download-local-edit" {
				f.write("Report.pdf", "local edit")

				want = port.MirrorConflict
			}

			if scenario == "still-writing" {
				if err := os.Chtimes(filepath.Join(f.dir, "Report.pdf"), now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
			}

			p = f.pass(port.MirrorRunOptions{})
			if !has(p, want) || !has(p, port.MirrorDraw) {
				t.Fatal("retry lost reconciliation", p)
			}

			if scenario == "move" {
				if f.read("Renamed.pdf") != "original" {
					t.Fatal(p)
				}
			} else if f.read("Report.pdf") != "new cloud version" {
				t.Fatal(p)
			}
		})
	}
}

// TestBadSidecarsDoNotBlockOriginals pins that a duplicate .mark or one without an ID, hash or size yields a warning
// and no drawing for its document, while other documents are drawn and downloaded, the pass repeats quietly, and a
// later cloud edit still downloads.
func TestBadSidecarsDoNotBlockOriginals(t *testing.T) {
	for _, damage := range []string{"duplicate", "id", "hash", "size"} {
		t.Run(damage, func(t *testing.T) {
			f, n, doc, mark := overlayFixture(t)

			switch damage {
			case "duplicate":
				f.c.seed("DOCUMENT/Document/Papers/REPORT.PDF.MARK", "other ink")
			case "id":
				mark.ID = ""
			case "hash":
				mark.Hash = ""
			case "size":
				mark.Size = nil
			}

			if damage != "duplicate" {
				for id := range f.c.entries {
					if strings.HasSuffix(f.c.entries[id].Path, ".mark") {
						f.c.entries[id] = mark
					}
				}
			}

			f.c.seed("DOCUMENT/Document/Papers/Other.pdf", "unaffected")
			f.c.seed("DOCUMENT/Document/Papers/Other.pdf.mark", "other ink")

			p := f.pass(port.MirrorRunOptions{})
			if !has(p, port.MirrorWarning) || !has(p, port.MirrorDraw) || n.calls != 1 || f.read("Report.pdf") != "original" || f.read("Other.pdf") != "unaffected" {
				t.Fatal(p, n.calls)
			}

			for _, a := range p.Actions {
				if a.Kind == port.MirrorDraw && a.Document == doc.ID {
					t.Fatal("bad sidecar was drawn", a)
				}
			}

			if quiet := f.pass(port.MirrorRunOptions{}); len(quiet.Actions) != 0 {
				t.Fatal("unchanged bad sidecar was noisy", quiet)
			}

			f.remoteChange("Report.pdf", "new original")

			p = f.pass(port.MirrorRunOptions{})
			if !has(p, port.MirrorDownload) || f.read("Report.pdf") != "new original" {
				t.Fatal(p)
			}
		})
	}
}

// migrationNotes is a notebook double whose Render writes "drawn " followed by the input bytes, so a test can tell
// which source a drawing came from.
type migrationNotes struct{ noteRender }

// Render reads the input file and writes "drawn " plus its content to target.
func (migrationNotes) Render(_ context.Context, input, target string, _ port.RenderOptions) (port.RenderReport, error) {
	data, err := os.ReadFile(input)
	if err != nil {
		return port.RenderReport{}, err
	}

	return port.RenderReport{}, os.WriteFile(target, append([]byte("drawn "), data...), 0o600)
}

// TestLegacyDrawingMigrationCollisions pins that a version 1 journal with legacy drawings whose new paths collide
// with other notebooks or a document overlay is migrated in either order: each legacy file is kept under the removed
// directory, each new drawing is correct, and the journal version is raised.
func TestLegacyDrawingMigrationCollisions(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy-first", true: "new-first"}[reverse], func(t *testing.T) {
			f := setup(t)
			f.spec.PullNew = true

			paths := []string{"notebooks/X.note", "documents/Y.note", "Z.note", "X.note"}
			if reverse {
				paths[0], paths[3] = paths[3], paths[0]
			}

			j := journal{Version: 1, Folder: f.remoteFolderID(), Path: strings.Trim(f.spec.Folder, "/"), Profile: f.spec.Profile, Items: map[string]entry{}}
			for _, p := range paths {
				c := f.c.seed("DOCUMENT/Document/Papers/"+p, "source "+p)
				out := domain.MirrorAnnotatedPath(p, "pdf")
				j.Items[c.ID] = entry{CloudPath: c.Path, Record: c.Hash, Drawn: c.Hash, Output: out}
				f.write(out, "legacy "+p)
			}

			f.c.seed("DOCUMENT/Document/Papers/Y.pdf", "original")
			f.c.seed("DOCUMENT/Document/Papers/Y.pdf.mark", "ink")
			// A renderer that accepts both notebooks and overlays.
			f.e.notes = migrationNotes{}

			b, err := json.Marshal(j)
			if err != nil {
				t.Fatal(err)
			}

			f.write(domain.MirrorJournalName, string(b))
			f.pass(port.MirrorRunOptions{})

			for _, p := range paths {
				old := domain.MirrorAnnotatedPath(p, "pdf")
				if f.read(".snctl-removed/"+old) != "legacy "+p {
					t.Fatal("lost legacy bytes", p)
				}

				if f.read(domain.MirrorAnnotatedPath("notebooks/"+p, "pdf")) != "drawn source "+p {
					t.Fatal(p)
				}
			}

			if f.read("_annotated/notebooks/X.pdf") != "drawn source X.note" || f.read("_annotated/documents/Y.pdf") != "drawn ink" {
				t.Fatal("new drawing was retired by legacy owner")
			}

			j = savedJournal(t, f)
			if j.Version <= 1 {
				t.Fatal("layout version not bumped", j.Version)
			}

			if p := f.pass(port.MirrorRunOptions{}); len(p.Actions) != 0 {
				t.Fatal(p)
			}
		})
	}
}

// remoteFolderID returns the ID of the cloud entry at the spec folder and fails the test when it is missing.
func (f *fixture) remoteFolderID() string {
	f.t.Helper()

	e, err := f.c.Stat(f.t.Context(), f.spec.Folder)
	if err != nil {
		f.t.Fatal(err)
	}

	return e.ID
}

// TestDrawingCaseOnlyRename pins that when a document or notebook is renamed in the cloud only by case, the drawing
// is published under the new name and the next pass is quiet. It skips on a case-sensitive file system.
func TestDrawingCaseOnlyRename(t *testing.T) {
	for _, notebook := range []bool{false, true} {
		t.Run(map[bool]string{false: "document", true: "notebook"}[notebook], func(t *testing.T) {
			f, n, doc, mark := overlayFixture(t)
			namespace, ext := "documents", ".pdf"

			if notebook {
				delete(f.c.entries, doc.ID)
				delete(f.c.entries, mark.ID)
				doc = f.c.seed("DOCUMENT/Document/Papers/Report.note", "note")
				f.e.notes = noteRender{}
				namespace, ext = "notebooks", ".note"
			}

			f.pass(port.MirrorRunOptions{})
			// Exercise the real filesystem alias rather than assuming the host is case-insensitive.
			if _, err := os.Stat(filepath.Join(f.dir, "_annotated", namespace, "REPORT.pdf")); err != nil {
				t.Skip("case-sensitive filesystem")
			}

			if err := f.c.Move(t.Context(), doc, "DOCUMENT/Document/Papers/REPORT"+ext); err != nil {
				t.Fatal(err)
			}

			if !notebook {
				if err := f.c.Move(t.Context(), mark, "DOCUMENT/Document/Papers/REPORT.pdf.mark"); err != nil {
					t.Fatal(err)
				}
			}

			f.pass(port.MirrorRunOptions{})

			if f.read("_annotated/"+namespace+"/REPORT.pdf") == "" {
				t.Fatal("drawing missing", n.calls)
			}

			if p := f.pass(port.MirrorRunOptions{}); len(p.Actions) != 0 {
				t.Fatal(p)
			}
		})
	}
}

// TestAmbiguousSidecarWarningChanges pins that an ambiguous stem-only .mark is warned about once, is silent while it
// stays the same, warns again when the sidecar changes, and warns again when the ambiguity returns after it had gone.
func TestAmbiguousSidecarWarningChanges(t *testing.T) {
	f, _, _, mark := overlayFixture(t)
	delete(f.c.entries, mark.ID)
	f.c.seed("DOCUMENT/Document/Papers/Report.mark", "legacy")

	epub := f.c.seed("DOCUMENT/Document/Papers/Report.epub", "epub")
	if p := f.pass(port.MirrorRunOptions{}); !has(p, port.MirrorWarning) {
		t.Fatal(p)
	}

	if p := f.pass(port.MirrorRunOptions{}); len(p.Actions) != 0 {
		t.Fatal("repeated ambiguity was noisy", p)
	}

	f.remoteChange("Report.mark", "changed legacy")

	if p := f.pass(port.MirrorRunOptions{}); !has(p, port.MirrorWarning) {
		t.Fatal("changed ambiguity did not warn", p)
	}

	delete(f.c.entries, epub.ID)
	f.pass(port.MirrorRunOptions{ForceDelete: true})
	f.c.seed("DOCUMENT/Document/Papers/Report.epub", "epub")

	if p := f.pass(port.MirrorRunOptions{}); !has(p, port.MirrorWarning) {
		t.Fatal("returning ambiguity did not warn", p)
	}
}

// TestDrawingOutputOwnerSwap pins that when two notebooks swap their cloud names, each takes the other's drawing
// path, the previous drawings are kept under the removed directory, and the next pass is quiet.
func TestDrawingOutputOwnerSwap(t *testing.T) {
	f := setup(t)
	f.spec.PullNew = true
	f.e.notes = migrationNotes{}
	a := f.c.seed("DOCUMENT/Document/Papers/A.note", "first")
	b := f.c.seed("DOCUMENT/Document/Papers/B.note", "second")
	f.pass(port.MirrorRunOptions{})

	if err := f.c.Move(t.Context(), a, "DOCUMENT/Document/Papers/B.note"); err != nil {
		t.Fatal(err)
	}

	if err := f.c.Move(t.Context(), b, "DOCUMENT/Document/Papers/A.note"); err != nil {
		t.Fatal(err)
	}

	f.pass(port.MirrorRunOptions{})

	if f.read("_annotated/notebooks/A.pdf") != "drawn second" || f.read("_annotated/notebooks/B.pdf") != "drawn first" {
		t.Fatal("outputs lost their owners")
	}

	if f.read(".snctl-removed/_annotated/notebooks/A.pdf") != "drawn first" || f.read(".snctl-removed/_annotated/notebooks/B.pdf") != "drawn second" {
		t.Fatal("displaced drawings lost")
	}

	if p := f.pass(port.MirrorRunOptions{}); len(p.Actions) != 0 {
		t.Fatal(p)
	}
}

// TestLegacyMigrationRetriesFailures pins that when a move or a journal write fails during migration of a legacy
// drawing, the next pass completes it and keeps the legacy file under the removed directory.
func TestLegacyMigrationRetriesFailures(t *testing.T) {
	for _, fault := range []string{"move", "write-journal"} {
		t.Run(fault, func(t *testing.T) {
			f := setup(t)
			f.spec.PullNew = true
			c := f.c.seed("DOCUMENT/Document/Papers/X.note", "note")
			j := journal{Version: 1, Folder: f.remoteFolderID(), Path: strings.Trim(f.spec.Folder, "/"), Items: map[string]entry{c.ID: {CloudPath: c.Path, Record: c.Hash, Drawn: c.Hash, Output: "_annotated/X.pdf"}}}

			data, err := json.Marshal(j)
			if err != nil {
				t.Fatal(err)
			}

			f.write(domain.MirrorJournalName, string(data))
			f.write("_annotated/X.pdf", "legacy")
			disk := f.e.disk

			f.e.disk = faultDisk{MirrorDisk: disk, root: func(r port.MirrorDirectory) port.MirrorDirectory { return faultRoot{MirrorDirectory: r, fail: fault} }}
			if _, err = f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{}); !errors.Is(err, errBoom) {
				t.Fatal(err)
			}

			f.e.disk = disk
			f.pass(port.MirrorRunOptions{})

			if f.read(".snctl-removed/_annotated/X.pdf") != "legacy" || f.read("_annotated/notebooks/X.pdf") != "%PDF notebook" {
				t.Fatal("migration retry lost content")
			}
		})
	}
}

// TestDrawingDisplacesDeletedOwner pins that when a notebook takes the name of a deleted one, its new drawing stays
// at the path, the deleted notebook's drawing is kept aside, and the deleted entry leaves the journal.
func TestDrawingDisplacesDeletedOwner(t *testing.T) {
	f := setup(t)
	f.spec.PullNew = true
	f.e.notes = migrationNotes{}
	live := f.c.seed("DOCUMENT/Document/Papers/A.note", "live")
	dead := f.c.seed("DOCUMENT/Document/Papers/B.note", "deleted")
	f.pass(port.MirrorRunOptions{})
	delete(f.c.entries, dead.ID)

	if err := f.c.Move(t.Context(), live, "DOCUMENT/Document/Papers/B.note"); err != nil {
		t.Fatal(err)
	}

	f.pass(port.MirrorRunOptions{ForceDelete: true})

	if f.read("_annotated/notebooks/B.pdf") != "drawn live" || f.read(".snctl-removed/_annotated/notebooks/B.pdf") != "drawn deleted" {
		t.Fatal("deleted owner retired the fresh drawing")
	}

	if _, ok := savedJournal(t, f).Items[dead.ID]; ok {
		t.Fatal("deleted owner still tracked")
	}

	if p := f.pass(port.MirrorRunOptions{}); len(p.Actions) != 0 {
		t.Fatal(p)
	}
}

// TestRejectedDrawingRevision pins that when the reader rejects a notebook or an overlay as bad content, the pass
// records the rejection, repeats only a warning without downloading again, and draws once the file changes in the
// cloud.
func TestRejectedDrawingRevision(t *testing.T) {
	for _, source := range []string{"notebook", "overlay"} {
		t.Run(source, func(t *testing.T) {
			f, _, doc, mark := overlayFixture(t)
			if source == "notebook" {
				delete(f.c.entries, doc.ID)
				delete(f.c.entries, mark.ID)
				doc = f.c.seed("DOCUMENT/Document/Papers/Report.note", "bad notebook")
			}

			f.e.notes = noteRender{err: port.ErrNotebookContent}
			req := &drawingRequests{Files: f.c}

			f.e.cloud = req
			if _, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{}); !errors.Is(err, port.ErrNotebook) {
				t.Fatal(err)
			}

			first := req.downloads
			if first == 0 || savedJournal(t, f).Items[doc.ID].RejectedDrawing == "" {
				t.Fatal("missing failure marker")
			}

			for range 2 {
				p := f.pass(port.MirrorRunOptions{})
				if len(p.Actions) != 1 || p.Actions[0].Kind != port.MirrorWarning || req.downloads != first {
					t.Fatal("repeated request or missing warning", p, req.downloads)
				}
			}

			f.e.notes = noteRender{}

			name := doc.Name
			if source == "overlay" {
				name = mark.Name
			}

			f.remoteChange(name, "readable now")

			if p := f.pass(port.MirrorRunOptions{}); !has(p, port.MirrorDraw) || req.downloads <= first || savedJournal(t, f).Items[doc.ID].RejectedDrawing != "" {
				t.Fatal(p, req.downloads)
			}
		})
	}
}

// TestTransientDrawingErrorsRetry pins that errors other than a content rejection, including one joined with a
// deadline and a cancellation, are not remembered as rejections, so each pass downloads and tries again.
func TestTransientDrawingErrorsRetry(t *testing.T) {
	for _, fault := range []error{port.ErrNotebook, port.ErrPage, port.ErrOptions, os.ErrPermission, port.ErrNotebookUnavailable, port.ErrRenderUnavailable, context.Canceled, errors.Join(port.ErrNotebookContent, context.DeadlineExceeded)} {
		t.Run(fault.Error(), func(t *testing.T) {
			f := setup(t)
			f.spec.PullNew = true
			c := f.c.seed("DOCUMENT/Document/Papers/Retry.note", "notebook")
			f.e.notes = noteRender{err: fault}
			req := &drawingRequests{Files: f.c}

			f.e.cloud = req
			for want := 1; want <= 3; want++ {
				_, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{})
				if !errors.Is(err, fault) || req.downloads != want || savedJournal(t, f).Items[c.ID].RejectedDrawing != "" {
					t.Fatal("transient failure suppressed", err, req.downloads)
				}
			}
		})
	}
}

// TestRejectionRetriesWithNewLibraryVersion pins that a rejection marker holds the linked library versions, and that
// a change of the reader or the renderer version clears the marker and tries the notebook again.
func TestRejectionRetriesWithNewLibraryVersion(t *testing.T) {
	for _, versions := range []string{"reader2/render1", "reader1/render2"} {
		t.Run(versions, func(t *testing.T) {
			f := setup(t)
			f.spec.PullNew = true
			c := f.c.seed("DOCUMENT/Document/Papers/X.note", "same bytes")
			req := &drawingRequests{Files: f.c}
			f.e.cloud = req

			f.e.notes = noteRender{err: port.ErrNotebookContent}
			if _, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{}); !errors.Is(err, port.ErrNotebookContent) {
				t.Fatal(err)
			}

			if marker := savedJournal(t, f).Items[c.ID].RejectedDrawing; !strings.Contains(marker, f.e.libraryVersions) {
				t.Fatalf("marker %q omits linked versions", marker)
			}

			f.e.libraryVersions = versions
			f.e.notes = noteRender{}

			p := f.pass(port.MirrorRunOptions{})
			if req.downloads != 2 || !has(p, port.MirrorDraw) || savedJournal(t, f).Items[c.ID].RejectedDrawing != "" {
				t.Fatal(p, req.downloads)
			}
		})
	}
}

// TestRejectionRequiresListedBytes pins that no rejection marker is stored when the downloaded bytes differ from the
// hash that was listed.
func TestRejectionRequiresListedBytes(t *testing.T) {
	f := setup(t)
	f.spec.PullNew = true
	c := f.c.seed("DOCUMENT/Document/Papers/X.note", "listed")
	f.c.data[c.ID] = "changed after listing"

	f.e.notes = noteRender{err: port.ErrNotebookContent}
	if _, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{}); !errors.Is(err, port.ErrNotebookContent) {
		t.Fatal(err)
	}

	if marker := savedJournal(t, f).Items[c.ID].RejectedDrawing; marker != "" {
		t.Fatal(marker)
	}
}

// TestRejectedNotebooksExcludedFromDeletionGuard pins that notebooks with a rejection marker do not count toward the
// deletion guard: one missing original is removed although two rejected notebooks vanish with it, and two missing
// originals out of a small tree are refused.
func TestRejectedNotebooksExcludedFromDeletionGuard(t *testing.T) {
	for _, missing := range []int{1, 2} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			f := setup(t)
			f.spec.PullNew = true
			f.e.notes = noteRender{err: port.ErrNotebookContent}
			f.c.seed("DOCUMENT/Document/Papers/keep.pdf", "keep")

			for i := range missing {
				f.c.seed(fmt.Sprintf("DOCUMENT/Document/Papers/%d.pdf", i), "original")
			}

			var rejected []port.Entry
			for _, name := range []string{"a", "b"} {
				rejected = append(rejected, f.c.seed("DOCUMENT/Document/Papers/"+name+".note", name))
			}

			if _, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{}); !errors.Is(err, port.ErrNotebookContent) {
				t.Fatal(err)
			}

			for i := range missing {
				delete(f.c.entries, f.remote(fmt.Sprintf("%d.pdf", i)).ID)
			}

			if missing == 1 {
				// Missing marker-only items must not inflate the number of deletions.
				for _, c := range rejected {
					delete(f.c.entries, c.ID)
				}
			}
			// With two real deletions the surviving markers cannot dilute the denominator.
			p := f.pass(port.MirrorRunOptions{})
			if has(p, port.MirrorRemove) != (missing == 1) {
				t.Fatalf("missing=%d actions=%+v", missing, p.Actions)
			}

			if missing == 1 {
				j := savedJournal(t, f)
				for _, c := range rejected {
					if _, ok := j.Items[c.ID]; ok {
						t.Fatal("missing notebook still tracked", c)
					}
				}

				if f.read(".snctl-removed/0.pdf") != "original" {
					t.Fatal("original missing")
				}
			}
		})
	}
}

// TestMissingNotebookWithoutOwnershipIsForgotten pins that a detached notebook that has lost its cloud entry and owns
// no output is dropped from the journal without any action, even with NoDelete.
func TestMissingNotebookWithoutOwnershipIsForgotten(t *testing.T) {
	f := setup(t)
	f.spec.PullNew, f.spec.NoDelete = true, true
	c := f.c.seed("DOCUMENT/Document/Papers/X.note", "notebook")

	f.e.notes = noteRender{err: port.ErrNotebookContent}
	if _, err := f.e.Pass(t.Context(), f.spec, port.MirrorRunOptions{}); !errors.Is(err, port.ErrNotebookContent) {
		t.Fatal(err)
	}

	r := drawingRun(t, f)
	// A detached notebook can also lose its last output to a new drawing owner.
	en := r.j.Items[c.ID]
	en.Detached = true

	r.j.Items[c.ID] = en
	if err := r.j.write(t.Context(), r.root); err != nil {
		t.Fatal(err)
	}

	if err := r.root.Close(); err != nil {
		t.Fatal(err)
	}

	delete(f.c.entries, c.ID)

	p := f.pass(port.MirrorRunOptions{})
	if _, ok := savedJournal(t, f).Items[c.ID]; ok || len(p.Actions) != 0 {
		t.Fatal("empty owner survived or scheduled a deletion", p)
	}
}
