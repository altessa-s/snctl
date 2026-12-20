// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package localfs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/altessa-s/snctl/internal/port"
)

const (
	// outputDirectoryMode is the permission mode, owner only, of created output directories.
	outputDirectoryMode = 0700
	// outputFileMode is the permission mode, owner only, of created output files.
	outputFileMode = 0600
)

// OpenRoot pins the output directory so renames cannot redirect later writes.
func (Files) OpenRoot(dir string) (port.OutputDirectory, error) {
	if err := os.MkdirAll(dir, outputDirectoryMode); err != nil {
		return nil, err
	}

	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}

	return &outputDirectory{root: r}, nil
}

// outputDirectory is an output directory opened as a root.
type outputDirectory struct{ root *os.Root }

// Close closes the root.
func (d *outputDirectory) Close() error { return d.root.Close() }

// check rejects links even when they point inside the root. Root operations
// independently prevent escape if a component changes after this observation.
func (d *outputDirectory) check(name string) error {
	if !filepath.IsLocal(name) {
		return fmt.Errorf("skipped: %s is not a local path", name)
	}

	parts := strings.Split(filepath.Clean(name), string(filepath.Separator))
	for i := range parts {
		part := filepath.Join(parts[:i+1]...)

		info, err := d.root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("skipped: %s cannot be accessed: %w", name, err)
		}

		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("skipped: %s is a link", part)
		}

		if !info.Mode().IsRegular() && !info.IsDir() {
			return fmt.Errorf("skipped: %s is not a regular file or directory", part)
		}

		if i < len(parts)-1 && !info.IsDir() {
			return fmt.Errorf("skipped: %s is not a directory", part)
		}
	}

	return nil
}

// Open opens the named file for reading after rejecting links on its path.
func (d *outputDirectory) Open(name string) (io.ReadCloser, error) {
	if err := d.check(name); err != nil {
		return nil, err
	}

	return d.root.Open(name)
}

// Info returns whether name exists, its type, size and modification time.
// A missing file gives a zero Info and no error.
func (d *outputDirectory) Info(name string) (port.FileInfo, error) {
	if err := d.check(name); err != nil {
		return port.FileInfo{}, err
	}

	fi, err := d.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return port.FileInfo{}, nil
	}

	if err != nil {
		return port.FileInfo{}, err
	}

	return port.FileInfo{Exists: true, Regular: fi.Mode().IsRegular(), Dir: fi.IsDir(), Size: fi.Size(), Modified: fi.ModTime()}, nil
}

// MkdirAll creates the named directory and its parents inside the root with the output directory mode.
func (d *outputDirectory) MkdirAll(name string) error {
	if err := d.check(name); err != nil {
		return err
	}

	return d.root.MkdirAll(name, outputDirectoryMode)
}

// Remove deletes the named file or empty directory inside the root.
func (d *outputDirectory) Remove(name string) error {
	if err := d.check(name); err != nil {
		return err
	}

	return d.root.Remove(name)
}

// SetModTime sets both the access and the modification time of the named file to stamp.
func (d *outputDirectory) SetModTime(name string, stamp time.Time) error {
	if err := d.check(name); err != nil {
		return err
	}

	return d.root.Chtimes(name, stamp, stamp)
}

// Produce writes to a temporary file beside name through write, and renames it over name only if write, the sync and
// the checks all succeed. The temporary file is removed on any failure.
func (d *outputDirectory) Produce(ctx context.Context, name string, write func(io.Writer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := d.check(name); err != nil {
		return err
	}

	parent, err := d.root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return fmt.Errorf("%s: cannot open output directory: %w", name, err)
	}

	defer func() { _ = parent.Close() }()

	temp := ".snctl-output-" + rand.Text()

	f, err := parent.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, outputFileMode)
	if err != nil {
		return fmt.Errorf("%s: cannot create output: %w", name, errors.Unwrap(err))
	}

	defer func() { _ = f.Close(); _ = parent.Remove(temp) }()

	if err = writeOutput(f, write); err != nil {
		return fmt.Errorf("%s: cannot write output: %w", name, err)
	}

	if err = ctx.Err(); err != nil {
		return err
	}

	if err = d.check(name); err != nil {
		return err
	}

	if err = parent.Rename(temp, filepath.Base(name)); err != nil {
		return fmt.Errorf("%s: cannot install output: %w", name, errors.Unwrap(err))
	}

	return nil
}

// writeOutput runs write on f, then syncs and closes f. All errors are joined, without the private file name.
func writeOutput(f *os.File, write func(io.Writer) error) error {
	w := outputWriter{f}
	return errors.Join(write(w), w.withoutPath(f.Sync()), w.withoutPath(f.Close()))
}

// outputWriter wraps the temporary output file. It strips the private file name from errors before a producer can
// wrap them.
type outputWriter struct{ file *os.File }

// Write writes p to the file, with the private file name removed from any error.
func (w outputWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	return n, w.withoutPath(err)
}

// WriteString writes s to the file, with the private file name removed from any error.
func (w outputWriter) WriteString(s string) (int, error) {
	n, err := w.file.WriteString(s)
	return n, w.withoutPath(err)
}

// ReadFrom copies r to the file, with the private file name removed from any error.
func (w outputWriter) ReadFrom(r io.Reader) (int64, error) {
	n, err := w.file.ReadFrom(r)
	return n, w.withoutPath(err)
}

// withoutPath returns the inner error of a *os.PathError that names the output file, and any other error unchanged.
func (w outputWriter) withoutPath(err error) error {
	if pe, ok := err.(*os.PathError); ok && pe.Path == w.file.Name() {
		return pe.Err
	}

	return err
}
