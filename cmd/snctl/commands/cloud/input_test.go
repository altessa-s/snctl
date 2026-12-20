// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package cloud

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/altessa-s/snctl/cmd/snctl/commands/cliutil"
	"github.com/altessa-s/snctl/internal/porttest"
)

// badWriter is an io.Writer whose Write always fails, to simulate a closed or broken output stream.
type badWriter struct{}

// Write always fails with a synthetic error.
func (badWriter) Write([]byte) (int, error) { return 0, errors.New("synthetic output failure") }

// badTerminal is an io.Reader with an invalid file descriptor, to simulate a terminal that cannot be put in raw mode.
type badTerminal struct{ io.Reader }

// Fd returns an invalid file descriptor.
func (badTerminal) Fd() uintptr { return ^uintptr(0) }

// TestPasswordAndCodeInput reads the password and the verification code from stdin and from a terminal, and expects
// an unusable terminal, a failing prompt writer and an empty code stream to return errors.
func TestPasswordAndCodeInput(t *testing.T) {
	t.Parallel()

	env := cliutil.NewEnv(cliutil.Streams{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard}, nil)
	for _, input := range []string{"synthetic-password\n", "synthetic-password\r\n", "synthetic-password"} {
		value, err := readPassword(env, bufio.NewReader(strings.NewReader(input)), true)
		if err != nil || value != "synthetic-password" {
			t.Fatal("password line parsing failed")
		}
	}

	env.Streams.IsTerminal = true

	env.Streams.In = badTerminal{strings.NewReader("")}
	if value, err := readPassword(env, nil, false); err == nil || value != "" {
		t.Fatal("bad terminal accepted")
	}

	env.Streams.Err = badWriter{}
	if value, err := readPassword(env, nil, false); err == nil || value != "" {
		t.Fatal("prompt failure ignored")
	}

	var out bytes.Buffer

	env.Streams.Err = &out
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())

	f := &porttest.Cloud{}
	if err := verifyLogin(cmd, env, f, bufio.NewReader(strings.NewReader("123456\n")), ""); err != nil {
		t.Fatal(err)
	}

	if out.String() != "Emailed code: " {
		t.Fatal("unexpected prompt")
	}

	if err := verifyLogin(cmd, env, f, bufio.NewReader(strings.NewReader("")), ""); err == nil {
		t.Fatal("code EOF accepted")
	}

	env.Streams.Err = badWriter{}
	if err := verifyLogin(cmd, env, f, bufio.NewReader(strings.NewReader("")), ""); err == nil {
		t.Fatal("code prompt failure ignored")
	}

	env.Streams.Err = &out
	p, done := cliutil.Progress(env.Streams, "transfer")
	p(1, 2)
	done()

	if !strings.Contains(out.String(), "50%") {
		t.Fatal("missing terminal progress")
	}

	if optionalText(new("comment")) != "comment" {
		t.Fatal("missing text")
	}
}
