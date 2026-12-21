// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package outdir

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"

	"github.com/altessa-s/snctl/internal/port"
)

// record is the JSON document stored in an output directory: the source it came from and the entry of each file
// already rendered.
type record struct {
	Source  port.OutputSource `json:"source"`
	Entries map[string]Entry  `json:"entries"`
}

// Source identifies a folder without retaining a token or a device secret.
func Source(ctx context.Context, cloud port.Files, top port.Entry) (port.OutputSource, error) {
	var source port.OutputSource

	if provider, ok := cloud.(port.OutputSourceReader); ok {
		var err error

		source, err = provider.OutputSource(ctx)
		if err != nil {
			return source, err
		}
	}

	source.FolderID, source.FolderPath = top.ID, top.Path

	return source, nil
}

// Opened is an output directory opened for a run: the directory confined to
// itself, the source the run writes from, and the record of the files an
// earlier run of that source left there.
type Opened struct {
	// Disk is the directory; the caller closes it.
	Disk *Files
	// Source identifies the cloud folder the run writes from.
	Source port.OutputSource
	// Old is the record of the earlier run, empty for a first run.
	Old map[string]Entry
}

// OpenRecord opens dir through files, checks that its record file name can
// be looked at, and loads the record when it belongs to top's source (with
// force, a foreign or broken record starts afresh). On failure nothing is
// left open.
func OpenRecord(ctx context.Context, files port.NotebookFiles, cloud port.Files, top port.Entry, dir, name string, force bool) (Opened, error) {
	disk, err := Open(files, dir)
	if err != nil {
		return Opened{}, err
	}

	opened, err := loadRecord(ctx, disk, cloud, top, dir, name, force)
	if err != nil {
		_ = disk.Close()

		return Opened{}, err
	}

	return opened, nil
}

// loadRecord is OpenRecord once disk is open.
func loadRecord(ctx context.Context, disk *Files, cloud port.Files, top port.Entry, dir, name string, force bool) (Opened, error) {
	if _, err := disk.Info(filepath.Join(dir, name)); err != nil {
		return Opened{}, err
	}

	source, err := Source(ctx, cloud, top)
	if err != nil {
		return Opened{}, err
	}

	old, err := Load(disk, dir, name, source, force)
	if err != nil {
		return Opened{}, err
	}

	return Opened{Disk: disk, Source: source, Old: old}, nil
}

// Load refuses to trust a foreign or legacy record. Force starts a new record;
// it never authorizes deleting files described by a different source.
func Load(files port.NotebookFiles, dir, name string, source port.OutputSource, force bool) (map[string]Entry, error) {
	r, err := files.Open(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Entry{}, nil
	}

	if err != nil {
		return nil, err
	}

	defer func() { _ = r.Close() }()

	var saved record
	if err = json.UnmarshalRead(io.LimitReader(r, maxRecord), &saved); err != nil {
		if force {
			return map[string]Entry{}, nil
		}

		return nil, fmt.Errorf("%w: output record is unreadable", port.ErrRefused)
	}

	if saved.Entries == nil || saved.Source != source {
		if force {
			return map[string]Entry{}, nil
		}

		return nil, fmt.Errorf("%w: output record belongs to a different or unknown cloud source; "+
			"use --force to start a new record without deleting the earlier source's files", port.ErrRefused)
	}

	for key := range saved.Entries {
		if !Local(key) {
			delete(saved.Entries, key)
		}
	}

	return saved.Entries, nil
}

// Store commits identity together with the completed entries.
func Store(ctx context.Context, files port.NotebookFiles, dir, name string, source port.OutputSource, entries map[string]Entry) error {
	return files.Produce(context.WithoutCancel(ctx), filepath.Join(dir, name), func(w io.Writer) error {
		return json.MarshalWrite(w, record{Source: source, Entries: entries}, json.Deterministic(true))
	})
}
