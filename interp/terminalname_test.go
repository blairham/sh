// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package interp_test

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/blairham/sh/internal/pty"
	. "github.com/blairham/sh/interp"
)

// The terminal a shell names is standard input's, then standard output's,
// then the controlling terminal by the name the front end gives it; standard
// error is never asked.
//
// Measured 2026-12-26 on zsh 5.9.3, `print -r -- "[$TTY]"` under `-f -c` and
// `-f -i -c` alike, inside `script -q /dev/null` for a controlling terminal
// and again after setsid(2) for none: stdin or stdout at the pseudo-terminal
// names it either way; with both elsewhere, `/dev/tty` with a controlling
// terminal and empty without one, **whether or not standard error is at a
// terminal** (#7741). The pair that says the controlling terminal decides and
// standard error does not is the two "standard error" rows: stderr held fixed
// at a terminal, the answer moves with the controlling terminal alone.
func TestTheTerminalNameFallsBackToTheControllingTerminal(t *testing.T) {
	control, terminal, err := pty.Open()
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	t.Cleanup(func() {
		_ = control.Close()
		_ = terminal.Close()
	})
	const controllingName = "/dev/tty"
	controlling := func() (string, bool) { return controllingName, true }
	for _, c := range []struct {
		name                  string
		stdin, stdout, stderr bool
		controlling           bool
		wantName              string
		wantHeld              bool
	}{
		{"nothing at all", false, false, false, false, "", false},
		{"standard input", true, false, false, false, terminal.Name(), true},
		{"standard output", false, true, false, false, terminal.Name(), true},
		{"standard input over the controlling terminal", true, false, false, true, terminal.Name(), true},
		{"standard output over the controlling terminal", false, true, false, true, terminal.Name(), true},
		{"only the controlling terminal", false, false, false, true, controllingName, true},
		{"standard error, with a controlling terminal", false, false, true, true, controllingName, true},
		{"standard error, without one", false, false, true, false, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var stdin io.Reader
			var stdout, stderr io.Writer = &bytes.Buffer{}, &bytes.Buffer{}
			if c.stdin {
				stdin = terminal
			}
			if c.stdout {
				stdout = terminal
			}
			if c.stderr {
				stderr = terminal
			}
			var asked func() (string, bool)
			if c.controlling {
				asked = controlling
			}
			r := newTestRunner(t, &Runner{
				Stdin: stdin, Stdout: stdout, Stderr: stderr, ControllingTerminal: asked,
			})
			name, held := r.TerminalName()
			if name != c.wantName || held != c.wantHeld {
				t.Errorf("TerminalName() = %q, %v; want %q, %v", name, held, c.wantName, c.wantHeld)
			}
		})
	}
}

// An interactive zsh's untrapped PIPE asks the same question `$TTY` does, so
// the controlling terminal alone is enough to carry on, and standard error at
// a terminal is not.
//
// Measured 2026-12-26 on zsh 5.9.3, `kill -PIPE $$; print after $?` under
// `-f -i -c` inside `script -q /dev/null` and again after setsid(2): standard
// input on the null device and output and error on a file writes `after 0`
// with a controlling terminal and exits 13 without one; with standard error
// left at the pseudo-terminal the answer is the same pair; standard output at
// it writes `after 0` either way (#7741).
func TestAnInteractivePipeAsksForTheControllingTerminal(t *testing.T) {
	const pipeExit = 13
	const (
		none     = 0
		onErrors = 2
		onOutput = 3
	)
	controlling := func() (string, bool) { return "/dev/tty", true }
	for _, c := range []struct {
		name        string
		interactive bool
		terminal    int
		controlling bool
		wantOut     string
		wantStatus  int
	}{
		{"only the controlling terminal", true, none, true, "after 0\n", 0},
		{"standard error and the controlling terminal", true, onErrors, true, "after 0\n", 0},
		{"standard error without one", true, onErrors, false, "", pipeExit},
		// The output is the terminal's here, so only the status is read.
		{"standard output without one", true, onOutput, false, "", 0},
		{"no terminal at all", true, none, false, "", pipeExit},
		{"killed when not interactive", false, none, true, "", 128 + pipeExit},
	} {
		t.Run(c.name, func(t *testing.T) {
			sem := killSem()
			sem.QuitResetRestoresTheDefault = Yes
			sem.SignalHandlerSeesEarlierStatus = Yes
			sem.InteractivePipe = InteractivePipeIgnoredAtATerminal
			var held *os.File
			if c.terminal != none {
				control, terminal, err := pty.Open()
				if err != nil {
					t.Skipf("no pseudo-terminal: %v", err)
				}
				t.Cleanup(func() {
					_ = control.Close()
					_ = terminal.Close()
				})
				held = terminal
			}
			var asked func() (string, bool)
			if c.controlling {
				asked = controlling
			}
			out, st := interactivePipeRun(
				t, &sem, c.interactive, c.terminal, held, asked, "kill -PIPE $$\necho after $?\n",
			)
			if out != c.wantOut {
				t.Errorf("output %q, want %q", out, c.wantOut)
			}
			if st != c.wantStatus {
				t.Errorf("status %d, want %d", st, c.wantStatus)
			}
		})
	}
}
