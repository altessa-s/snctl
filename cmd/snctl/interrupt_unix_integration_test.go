// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

//go:build integration && !windows

package main

import (
	"os"
	"os/exec"
)

// prepareInterrupt does nothing on Unix. The Windows version puts the child in its own process group so that a
// console break reaches only it.
func prepareInterrupt(*exec.Cmd) {}

// interruptProcess sends p an interrupt signal.
func interruptProcess(p *os.Process) error { return p.Signal(os.Interrupt) }
