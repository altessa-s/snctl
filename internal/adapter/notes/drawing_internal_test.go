//go:build cgo

// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license in the LICENSE file.

package notes

import (
	"testing"

	"github.com/altessa-s/snspd-go"
)

func TestDrawingDimensionsDoNotRetainParserModel(t *testing.T) {
	d := &snspd.Drawing{Canvas: snspd.Canvas{HasWidth: true, HasHeight: true, Width: 120, Height: 80}}
	info := drawingInfo(d)
	if info.Width == &d.Canvas.Width || info.Height == &d.Canvas.Height {
		t.Fatal("a dimension pointer retains the drawing and all its tiles")
	}
}
