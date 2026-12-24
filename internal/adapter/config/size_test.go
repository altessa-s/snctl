// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package config

import (
	"strings"
	"testing"
)

// TestParseSizeIsExact pins that ParseSize counts bytes in integers: 2^53+1, which float64 cannot hold, survives as a bare count,
// with a unit and as a fraction of a unit, and the largest int64 is accepted while one byte more, or a unit that pushes a count
// past it, is refused. The syntax float parsing accepted still parses: fractions, a leading or trailing dot, spaces and any case.
func TestParseSizeIsExact(t *testing.T) {
	const above53 = 1<<53 + 1

	for in, want := range map[string]int64{
		"9007199254740993":                    above53,
		"9007199254740993B":                   above53,
		"9007199254740.993KB":                 above53,
		"8796093022208.0009765625KiB":         above53,
		"9223372036854775807":                 1<<63 - 1,
		"8388607.99999999999TiB":              8388607<<40 + (1<<40)*99999999999/100000000000,
		"1.5 GB":                              1_500_000_000,
		"1.5GiB":                              3 << 29,
		".5KiB":                               512,
		"5.":                                  5,
		" 64 kib ":                            64 << 10,
		"0.0000000001":                        0,
		"0." + strings.Repeat("9", 40) + "KB": 999,
	} {
		if got, ok := ParseSize(in); !ok || got != want {
			t.Errorf("ParseSize(%q) = (%d, %v), want %d", in, got, ok, want)
		}
	}

	for _, in := range []string{
		"9223372036854775808",
		"9223372036854775807.5KB",
		"8388608TiB",
		"9007199254740993TB",
		"99999999999999999999",
		"", ".", "MiB", "-1", "+1", "1e3", "1.2.3MiB", "4 G iB", "1,5MB",
	} {
		if got, ok := ParseSize(in); ok {
			t.Errorf("ParseSize(%q) = %d, accepted", in, got)
		}
	}
}
