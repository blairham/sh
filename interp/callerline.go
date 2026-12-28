// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// The line a call was made from, kept as one number that calls and sourced
// files write and a script may read and assign. One dialect exposes it as a
// parameter of its own namespace; the core keeps it and names none of it.
//
// It is **written by entering and leaving**, not computed from the stack, and
// that is the measurement: a value nothing restores cannot be read off the
// frames. Measured 2026-12-28 on ksh93u+ 2012-08-01 as `${.sh.lineno}`, five
// runs a row, every run identical, from script files and from `-c`:
//
//	at the top of a script or a -c string          0, and set
//	inside `function f`, called from line 6         6
//	after it returns, an assignment of 50 inside    6 (the call's line again)
//	inside `g()`, whatever it held before           0
//	after `g` returns from line 5                   5
//	`g` called from line 4 of `function f`          4 after it returns, in f
//	in text eval runs, `eval ":\n:\ng"`             3, the text's own line
//	inside a sourced file, on any of its lines      1
//	after the `.` returns, 33 assigned before it    33
//	a sourced file that assigns 50, after it        what was there before
//	`(g; …)` and `$(g)`                             the copy moves, the
//	                                                shell's own does not
//	`.sh.lineno=2+3`, `.sh.lineno=abc`              5 and 0: arithmetic
//
// So the rule is the **kind of unit**: a call of either spelling leaves its
// own line behind it when it returns, a `function` call starts from that line
// and a `name()` call from none, and a sourced file starts from 1 and hands
// back what it found. A DEBUG trap writes the line as well there, at a point
// this shell does not fire the trap at — see the spec's `.sh.lineno` table.

// CallerLine is the number calls and sourced files leave behind, as above.
func (r *Runner) CallerLine() int { return r.callerLine }

// WriteCallerLine is an assignment to it, read as arithmetic.
func (r *Runner) WriteCallerLine(text string) { r.callerLine = r.arithLevel(text) }

// WriteTheCommandsLine leaves the running command's line in it, which is
// what a DEBUG firing does in the dialect that exposes the number. Measured
// 2026-12-28 on ksh93u+ 2012-08-01 from a script file, five runs, every run
// identical: an action printing `T${.sh.lineno}` over a `for` head on line 2,
// its `echo "a${.sh.lineno}"` on 4, a call on 10 of a `function` whose
// `echo` is on 7, and an `echo "x${.sh.lineno}"` on 11 writes `T2 T4 a2 T10
// T7 f10 T11 x10`: each firing leaves its own line, and a word expanded
// before the firing reads the one before it (#8001).
func (r *Runner) WriteTheCommandsLine() { r.callerLine = r.line }

// enterCallLine is a function call starting, from the line the call is on,
// and returns that line, which leaveCallLine leaves behind at the return. A
// line rather than a closure, so a call allocates nothing for it.
func (r *Runner) enterCallLine(keyword bool) int {
	at := r.line
	r.callerLine = 0
	if keyword {
		r.callerLine = at
	}
	return at
}

// leaveCallLine is a function call returning to the line it was made on.
func (r *Runner) leaveCallLine(at int) { r.callerLine = at }

// enterSourcedLine is a sourced file starting, and returns what its end does:
// put back the number the file found.
func (r *Runner) enterSourcedLine() func() {
	saved := r.callerLine
	r.callerLine = 1
	return func() { r.callerLine = saved }
}
