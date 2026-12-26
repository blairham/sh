// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package interp_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"syscall"
	"testing"

	"github.com/blairham/sh/internal/pty"
	. "github.com/blairham/sh/interp"
	"github.com/blairham/sh/syntax"
)

// An interactive shell answers an untrapped PIPE it sends itself in one of
// two ways, and the second turns on whether the shell holds a terminal.
//
// Measured 2026-12-26, `kill -PIPE $$; echo after $?` under `-i -c` over
// pipes with no controlling terminal and again at a pseudo-terminal: bash
// 5.3, bash 3.2, ksh93u+, dash and BusyBox ash die of it either way; zsh
// 5.9.3 exits 13 with no terminal, running its EXIT trap, and writes `after
// 0` at one, through `trap - PIPE` too. Without `-i` every one of them dies
// of it, zsh at a terminal included (#7109).
func TestAnInteractiveShellAnswersAPipeItsOwnWay(t *testing.T) {
	const pipeKilled = 128 + int(syscall.SIGPIPE)
	const pipeExit = int(syscall.SIGPIPE)
	// Where the terminal is put: nowhere, on standard input alone, or on
	// standard error alone. Standard output is always the buffer read back.
	const (
		none = iota
		onInput
		onErrors
	)
	for _, c := range []struct {
		name        string
		answer      InteractivePipeAnswer
		interactive bool
		terminal    int
		src         string
		wantOut     string
		wantStatus  int
	}{
		{
			"the default action", InteractivePipeKills, true, none,
			"kill -PIPE $$\necho after\n", "", pipeKilled,
		},
		{
			"the default action at a terminal", InteractivePipeKills, true, onInput,
			"kill -PIPE $$\necho after\n", "", pipeKilled,
		},
		{
			"unanswered, the default action", InteractivePipeUnspecified, true, onInput,
			"kill -PIPE $$\necho after\n", "", pipeKilled,
		},
		{
			"an exit with no terminal", InteractivePipeIgnoredAtATerminal, true, none,
			"kill -PIPE $$\necho after\n", "", pipeExit,
		},
		{
			"the exit runs the EXIT trap", InteractivePipeIgnoredAtATerminal, true, none,
			"trap 'echo \"bye $?\"' EXIT\nkill -PIPE $$\necho after\n", "bye 13\n", pipeExit,
		},
		{
			"the exit's EXIT trap names the status", InteractivePipeIgnoredAtATerminal, true, none,
			"trap 'exit 3' EXIT\nkill -PIPE $$\necho after\n", "", 3,
		},
		{
			"the exit after parentheses run on", InteractivePipeIgnoredAtATerminal, true, none,
			"(kill -PIPE $$; echo in); echo after\n", "in\n", pipeExit,
		},
		{
			"the exit through a reset", InteractivePipeIgnoredAtATerminal, true, none,
			"trap - PIPE\nkill -PIPE $$\necho after\n", "", pipeExit,
		},
		{
			"the exit only when interactive", InteractivePipeIgnoredAtATerminal, false, none,
			"kill -PIPE $$\necho after\n", "", pipeKilled,
		},
		{
			"ignored at a terminal on standard input", InteractivePipeIgnoredAtATerminal, true, onInput,
			"kill -PIPE $$\necho after $?\n", "after 0\n", 0,
		},
		{
			// Not a terminal the shell holds: standard error is not asked,
			// and there is no controlling terminal here (#7741).
			"an exit with only standard error at a terminal", InteractivePipeIgnoredAtATerminal, true, onErrors,
			"kill -PIPE $$\necho after $?\n", "", pipeExit,
		},
		{
			"ignored through a reset", InteractivePipeIgnoredAtATerminal, true, onInput,
			"trap - PIPE\nkill -PIPE $$\necho after\n", "after\n", 0,
		},
		{
			"a handler still runs at a terminal", InteractivePipeIgnoredAtATerminal, true, onInput,
			"trap 'echo T' PIPE\nkill -PIPE $$\necho after\n", "T\nafter\n", 0,
		},
		{
			"killed at a terminal when not interactive", InteractivePipeIgnoredAtATerminal, false, onInput,
			"kill -PIPE $$\necho after\n", "", pipeKilled,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			sem := killSem()
			sem.QuitResetRestoresTheDefault = Yes
			sem.SignalHandlerSeesEarlierStatus = Yes
			sem.InteractivePipe = c.answer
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
			out, st := interactivePipeRun(t, &sem, c.interactive, c.terminal, held, nil, c.src)
			if out != c.wantOut {
				t.Errorf("output %q, want %q", out, c.wantOut)
			}
			if st != c.wantStatus {
				t.Errorf("status %d, want %d", st, c.wantStatus)
			}
		})
	}
}

// interactivePipeRun runs src with the terminal, if there is one, on standard
// input (where is 1), standard error (where is 2) or standard output (where
// is 3), with controlling as the Runner's ControllingTerminal, and reports
// what it wrote to standard output and its status.
func interactivePipeRun(
	t *testing.T, sem *Semantics, interactive bool, where int, terminal *os.File,
	controlling func() (string, bool), src string,
) (string, int) {
	t.Helper()
	f, err := syntax.Parse(src, syntax.Core())
	if err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	var stdin io.Reader
	var stdout io.Writer = &o
	var stderr io.Writer = &e
	switch where {
	case 1:
		stdin = terminal
	case 2:
		stderr = terminal
	case 3:
		stdout = terminal
	}
	r := newTestRunner(t, &Runner{
		Stdin: stdin, Stdout: stdout, Stderr: stderr, Semantics: sem,
		Name: "testsh", Interactive: interactive, ControllingTerminal: controlling,
	})
	st, rerr := r.Run(context.Background(), f)
	if rerr != nil {
		t.Fatalf("run: %v", rerr)
	}
	return o.String(), st
}
