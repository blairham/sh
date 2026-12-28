// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// SubshellCount is the depth a shell that runs its subshells without forking
// reports: the subshells run in place since the nearest process, or what a
// script last wrote over that.
//
// It is a different count from [Runner.SubshellDepth], which counts every
// boundary. This one counts only the boundaries the shell does not fork for,
// so a fork starts it again. Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`
// and a script file, `${.sh.subshell}` read where the row says, five runs
// each, every run identical:
//
//	top level, a pipeline element, `( … ) &`, `{ … } &`  0
//	( … ), $( … ), `…`, ${ …; }                          1
//	( ( … ) ), $( ( … ) ), $( echo x | ( … ) )            2
//	$( { ( … ); :; } | cat )                              1   the stage is a process
//	$( ( … ) & wait ), ( : & … ); :                       0   the job makes it one
//	( ulimit -c 0; … ); :, ( exec >/dev/null; … ); :     0   and so do these
//	( ulimit -c; … ); :, ( exec 3>/dev/null; … ); :      1   but not these
//
// **What decides is whether the subshell is a process.** Parentheses,
// command substitutions and `${ …; }` run in the shell and add one; a
// background job, a coprocess, a pipeline element that is not the last and a
// process substitution are forks and start from none. And a subshell run in
// place *becomes* a process the moment it starts a job, sets a resource
// limit or moves its standard output for good — from there it reads 0.
//
// **Parentheses that are the last thing a process runs are that process.**
// `-c '( … )'` reads 0 where `-c '( … ); :'` reads 1, and the same holds for
// the last command of a background job, of a pipeline element and of a
// process substitution — the tail tailexec.go already follows, through `&&`,
// `if`, `case` and an `eval`'s text, not into a loop, and not with a trap set
// (`trap 'echo t' EXIT; ( … )` is 1). A script file has no last command.
//
// **A write lasts until a subshell starts or ends.** `.sh.subshell=5` reads 5,
// in a fork too, and in the parentheses a process ends on; `( … )`, `$( … )`
// and `${ …; }` read their own depth, and after one of them ends the shell
// reads its own again — 0, not 5.
func (r *Runner) SubshellCount() int { return r.subshellCountShown }

// WriteSubshellCount is an assignment to the count SubshellCount reads, as an
// arithmetic expression: `abc` is 0 and `2+3` is 5, measured on the same
// build. It lasts until a subshell starts or ends.
func (r *Runner) WriteSubshellCount(text string) {
	r.subshellCountShown = r.arithLevel(text)
}

// countAsAFork makes this copy of parent a process of its own: a background
// job, a coprocess, a pipeline element, a process substitution. It runs no
// subshell in place yet, and reads what its parent read.
func (r *Runner) countAsAFork(parent *Runner) {
	r.subshellsInPlace, r.subshellCountShown = 0, parent.subshellCountShown
}

// countAsTheSameShell makes this copy of parent count as parent does: the
// last element of a pipeline the shell runs itself, and parentheses that are
// the process they are the last command of.
func (r *Runner) countAsTheSameShell(parent *Runner) {
	r.subshellsInPlace, r.subshellCountShown = parent.subshellsInPlace, parent.subshellCountShown
}

// leaveASubshellRunInPlace is what a subshell ending in this shell does to
// the count: what a script wrote is gone, and the shell's own depth is read.
func (r *Runner) leaveASubshellRunInPlace() {
	r.subshellCountShown = r.subshellsInPlace
}

// becomeAProcess is a subshell run in place turning into a process of its own,
// which starting a job, setting a resource limit and moving standard output
// for good each do. A process already is one, and nothing changes.
func (r *Runner) becomeAProcess() {
	if r.subshellsInPlace > 0 {
		r.subshellsInPlace, r.subshellCountShown = 0, 0
	}
}

// parenthesesAreTheProcess is whether these parentheses are the last thing a
// process runs, which makes them that process rather than a subshell in it.
func (r *Runner) parenthesesAreTheProcess(c *syntax.Subshell) bool {
	return r.subshellsInPlace == 0 && r.isTail(c) && !r.tailInALoop && !r.holdsATrapWithAnAction()
}
