// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license in the LICENSE file.

package notebooks_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altessa-s/snctl/internal/adapter/localfs"
	"github.com/altessa-s/snctl/internal/port"
	"github.com/altessa-s/snctl/internal/porttest"
)

// sourceRenderer wraps the porttest.Renderer double and records the source PDF and page of the last Render call. When
// a source is given it also reports one dropped sheet through Diagnostics, as an overlay would.
type sourceRenderer struct {
	porttest.Renderer
	source []byte
	page   int
}

// Render records a copy of source and the page, reports the dropped sheet for an overlay, and delegates to the wrapped
// renderer.
func (r *sourceRenderer) Render(ctx context.Context, data, source []byte, o port.RenderOptions, w io.Writer) (int, error) {
	r.source, r.page = bytes.Clone(source), o.Page
	if len(source) > 0 && o.Diagnostics != nil {
		o.Diagnostics.SheetsDropped = 1
	}

	return r.Renderer.Render(ctx, data, source, o, w)
}

// sourceFetch is a fetcher double for cloud sources. It resolves every query to cloud/Report.pdf.mark, serves the
// bytes "source" for reads, and can fail Resolve or Read, or report the PDF as missing.
type sourceFetch struct {
	port.Fetch
	readErr, resolveErr error
	missing             bool
}

// Resolve returns an entry named after query with the fixed path cloud/Report.pdf.mark, and resolveErr.
func (f sourceFetch) Resolve(_ context.Context, query string) (port.Entry, error) {
	return port.Entry{Name: path.Base(query), Path: "cloud/Report.pdf.mark"}, f.resolveErr
}

// Read returns readErr if set, port.ErrNotFound for a .pdf when missing is set, and otherwise the bytes "source".
func (f sourceFetch) Read(_ context.Context, query string, _ port.Progress) (port.Entry, []byte, error) {
	if f.readErr != nil {
		return port.Entry{}, nil, f.readErr
	}

	if path.Ext(query) == ".pdf" && f.missing {
		return port.Entry{}, nil, port.ErrNotFound
	}

	return port.Entry{Name: path.Base(query)}, []byte("source"), nil
}

// TestSourcePDFSelection pins which source PDF a .mark render uses: the PDF next to the sidecar, an explicit Source,
// or the cloud source, with none for an EPUB or no PDF, and that a bad or empty source, an unsupported format or a
// notebook with --source is an options error.
func TestSourcePDFSelection(t *testing.T) {
	for _, tc := range []struct {
		query, source, sibling string
		overlay                bool
	}{
		{"Report.pdf.mark", "", "Report.pdf", true},
		{"Report.mark", "", "Report.pdf", true},
		{"Report.mark", "other.pdf", "other.pdf", true},
		{"Report.epub.mark", "", "", false},
		{"Report.mark", "", "", false},
		{"cloud/Report.pdf.mark", "", "", true},
	} {
		t.Run(tc.query+tc.source+tc.sibling, func(t *testing.T) {
			s, d := setup()
			r := &sourceRenderer{Pages: 3}
			s.Renderer = r
			s.Fetch = sourceFetch{}

			if tc.query != "cloud/Report.pdf.mark" {
				d.Data[tc.query] = []byte("mark")
			}

			if tc.sibling != "" {
				d.Data[tc.sibling] = []byte("source")
			}

			report, err := s.Render(t.Context(), tc.query, "out.pdf", port.RenderOptions{Source: tc.source})
			if err != nil || report.SheetsOnly == tc.overlay || (len(r.source) > 0) != tc.overlay {
				t.Fatal(report, err, string(r.source))
			}

			if tc.overlay && len(report.Warnings) != 1 {
				t.Fatal(report)
			}
		})
	}

	s, d := setup()
	d.Data["Report.mark"], d.Data["Report.pdf"] = []byte("mark"), []byte("source")
	s.Reader = porttest.NoteReader{Notebook: port.Notebook{Kind: "mark", Pages: []port.NotePage{{Number: 22}}}}
	r := &sourceRenderer{Pages: 1}
	s.Renderer = r

	var out bytes.Buffer

	report, err := s.Render(t.Context(), "Report.mark", "-", port.RenderOptions{Format: "png", Page: 1, Writer: &out})
	if err != nil || r.page != 1 || report.SheetsOnly || out.Len() == 0 {
		t.Fatal(report, err, r.page)
	}

	for _, opts := range []port.RenderOptions{{Source: "bad.epub"}, {Format: "svg", Page: 1}, {Format: "png"}} {
		if _, err := s.Render(t.Context(), "Report.mark", "", opts); !errors.Is(err, port.ErrOptions) {
			t.Fatal(err)
		}
	}

	d.Data["empty.pdf"] = nil

	if _, err := s.Render(t.Context(), "Report.mark", "", port.RenderOptions{Source: "empty.pdf"}); !errors.Is(err, port.ErrOptions) {
		t.Fatal(err)
	}

	s.Reader = porttest.NoteReader{Notebook: port.Notebook{Kind: "note", Pages: []port.NotePage{{Number: 1}}}}
	if _, err := s.Render(t.Context(), "local.note", "", port.RenderOptions{Source: "Report.pdf"}); !errors.Is(err, port.ErrOptions) {
		t.Fatal(err)
	}
}

// TestCloudSourceFailures pins that a missing cloud PDF is skipped unless named with Source, and that Resolve and Read
// errors come back unchanged.
func TestCloudSourceFailures(t *testing.T) {
	for _, tc := range []struct {
		f      sourceFetch
		source string
		want   error
	}{
		{f: sourceFetch{missing: true}},
		{f: sourceFetch{resolveErr: fs.ErrPermission}, want: fs.ErrPermission},
		{f: sourceFetch{readErr: fs.ErrPermission}, want: fs.ErrPermission},
		{f: sourceFetch{missing: true}, source: "cloud/source.pdf", want: port.ErrNotFound},
	} {
		s, _ := setup()
		s.Fetch = tc.f

		_, err := s.Render(t.Context(), "cloud/Report.pdf.mark", "out.pdf", port.RenderOptions{Source: tc.source})
		if !errors.Is(err, tc.want) {
			t.Fatal(err, tc.want)
		}
	}
}

// TestRelativeLocalSourcesWithRealFiles pins, with real files in a temporary directory, that local .mark files pick
// their sibling PDF, that an explicit relative, extensionless, absolute or cloud Source is used as given.
func TestRelativeLocalSourcesWithRealFiles(t *testing.T) {
	t.Chdir(t.TempDir())

	for name, body := range map[string]string{"Report.pdf.mark": "mark", "Report.mark": "mark", "Report.pdf": "local PDF", "source-without-extension": "explicit PDF"} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ query, source, want string }{
		{"Report.pdf.mark", "", "local PDF"},
		{"Report.mark", "", "local PDF"},
		{"Report.pdf.mark", "Report.pdf", "local PDF"},
		{"Report.pdf.mark", "source-without-extension", "explicit PDF"},
		{"Report.pdf.mark", "/cloud/source.pdf", "source"},
	} {
		t.Run(tc.query+tc.source, func(t *testing.T) {
			s, _ := setup()
			s.Files = localfs.Files{}
			s.Fetch = sourceFetch{}
			r := &sourceRenderer{Pages: 1}
			s.Renderer = r

			report, err := s.Render(t.Context(), tc.query, "out.pdf", port.RenderOptions{Source: tc.source})
			if err != nil || report.SheetsOnly || string(r.source) != tc.want {
				t.Fatal(report, err, string(r.source))
			}
		})
	}
	// An existing absolute local source remains usable as documented.
	abs, err := filepath.Abs("Report.pdf")
	if err != nil {
		t.Fatal(err)
	}

	s, _ := setup()

	s.Files = localfs.Files{}
	if _, err = s.Render(t.Context(), "Report.pdf.mark", "out.pdf", port.RenderOptions{Source: abs}); err != nil {
		t.Fatal(err)
	}
}

// TestAmbiguousLegacySource pins that a stem-only .mark with both a PDF and an EPUB renders without overlay and with
// one warning that suggests --source, and that an explicit Source resolves the ambiguity.
func TestAmbiguousLegacySource(t *testing.T) {
	t.Chdir(t.TempDir())

	for _, name := range []string{"Report.mark", "Report.pdf", "Report.epub"} {
		if err := os.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s, _ := setup()
	s.Files = localfs.Files{}
	r := &sourceRenderer{Pages: 1}
	s.Renderer = r

	report, err := s.Render(t.Context(), "Report.mark", "out.pdf", port.RenderOptions{})
	if err != nil || !report.SheetsOnly || len(report.Warnings) != 1 || len(r.source) != 0 {
		t.Fatal(report, err, string(r.source))
	}

	if !strings.Contains(report.Warnings[0], "or --source") {
		t.Fatal("render omitted its source override hint", report.Warnings)
	}

	report, err = s.Render(t.Context(), "Report.mark", "out.pdf", port.RenderOptions{Source: "Report.pdf"})
	if err != nil || report.SheetsOnly || string(r.source) != "Report.pdf" {
		t.Fatal(report, err, string(r.source))
	}
}

// TestCloudRenderBypassesRelativeLocalNamesake pins that rendering the cloud path /cloud/Report.pdf.mark uses the
// cloud source, not a local cloud/Report.pdf file with the same relative name.
func TestCloudRenderBypassesRelativeLocalNamesake(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.Mkdir("cloud", 0o700); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"Report.pdf", "Report.pdf.mark"} {
		if err := os.WriteFile(filepath.Join("cloud", name), []byte("local namesake"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	s, _ := setup()
	s.Files = localfs.Files{}
	s.Fetch = sourceFetch{}
	r := &sourceRenderer{Pages: 1}
	s.Renderer = r

	report, err := s.Render(t.Context(), "/cloud/Report.pdf.mark", "out.pdf", port.RenderOptions{})
	if err != nil || report.SheetsOnly || string(r.source) != "source" {
		t.Fatal("cloud render read a relative local namesake", report, err, string(r.source))
	}
}
