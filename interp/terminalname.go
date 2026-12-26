// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"os"

	"github.com/blairham/sh/internal/opened"
	"github.com/blairham/sh/internal/tty"
)

// TerminalName is the path of the terminal this shell holds, and false where
// it holds none or the kernel will not name it. Which terminal that is, is
// heldTerminal's answer.
//
// The name comes from `internal/opened`, which is the package that already
// asks a descriptor what it is called — `F_GETPATH` on one kernel and
// `/proc/self/fd` on the other. The standard library has no `ttyname`, and a
// second implementation of the question beside the gate's is exactly the
// shape this tree keeps finding as two copies that drift. A controlling
// terminal reached with no descriptor on it is named as
// Runner.ControllingTerminal names it.
//
// **False and the empty string are different answers** and a caller must not
// fold them: a kernel that declines to name a descriptor has not said the
// terminal is nowhere, and a dialect writes its own word for each.
func (r *Runner) TerminalName() (string, bool) {
	f, controlling, held := r.heldTerminal()
	if !held {
		return "", false
	}
	if f == nil {
		return controlling, true
	}
	return opened.Path(f)
}

// heldTerminal is the terminal this shell holds in the sense the shell that
// names one means it: standard input if it is a terminal, then standard
// output, then the one remembered, then the process's controlling terminal.
// The file is nil where only the last of those answered, and then controlling
// is its name.
//
// **Standard error is not asked, and the controlling terminal is**, and the
// two were one mistake. Measured 2026-12-26 on zsh 5.9.3, `$TTY` under each
// arrangement of the three streams, inside `script -q /dev/null` and again in
// a session of its own with no controlling terminal:
//
//	stdin  stdout  stderr   controlling    $TTY
//	tty    any     any      either         the pseudo-terminal
//	null   tty     any      either         the pseudo-terminal
//	null   file    tty      yes            /dev/tty
//	null   file    tty      no             (empty)
//	null   file    file     yes            /dev/tty
//	null   file    file     no             (empty)
//
// So the controlling terminal decides once the first two streams have said
// nothing, and the third never does: held fixed at a terminal, standard error
// gives `/dev/tty` with a controlling terminal and nothing without one. The
// same holds in a second pseudo-terminal that is not the controlling one,
// which rules out the name merely being standard error's: zsh still says
// `/dev/tty`. And an interactive shell's untrapped PIPE follows it exactly:
// ignored in the four rows that name something, the exit at 13 in the two
// that do not (#7741). Runner.terminal asks all three streams and no
// controlling terminal, which is the right reading for the window size and
// `read -k` it serves and is not this one.
//
// The remembered terminal is the one Runner.terminal keeps, which may have
// been found on standard error by an earlier read of the window size. zsh
// finds its terminal once at startup and keeps it, so a remembered one is
// the closer answer once the streams have moved, and the gap is a shell whose
// only terminal ever was standard error and which has since asked about its
// window.
func (r *Runner) heldTerminal() (f *os.File, controlling string, held bool) {
	for _, s := range []any{r.stdin(), r.stdout()} {
		if f, ok := s.(*os.File); ok && tty.IsTerminal(f) {
			r.windowTerminal = f
			return f, "", true
		}
	}
	if r.windowTerminal != nil {
		return r.windowTerminal, "", true
	}
	if r.ControllingTerminal != nil {
		if name, ok := r.ControllingTerminal(); ok {
			return nil, name, true
		}
	}
	return nil, "", false
}
