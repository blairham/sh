// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"syscall"

	"github.com/blairham/sh/syntax"
)

// A program a background job's body runs, and that a signal kills, is one of
// two things. Where the fork running the body would have exec'd it — the
// body's last command, followed into a function's last command — the program
// *is* the job, and its death is the job's, reported by the job's notice.
// Anywhere else the fork ran it as a child and waited, so the death is a
// foreground program's, reported as one: the program's own notice, written
// as it ends, and the job goes on or ends at 128+N with nothing more said.
//
// Measured 2026-11-30 under `-c`, each shell in a process group of its own, K
// being `/bin/sh -c 'kill -USR1 $$'`:
//
//	{ K; echo x; } & wait $!       GNU bash 5.3.20, /bin/dash and ksh93u+
//	                               each write their notice for K, then x,
//	                               and st=0; zsh 5.9.2 writes no notice
//	f() { K; echo y; }; f &        the same, before y
//	K && : &                       bash: K's notice, st=158
//
// where this shell wrote nothing for the first two and, for the third, the
// job's notice naming the whole list (#7430). The notice is reportKilled's,
// so each dialect's own wording and its own answer to whether a killed
// command is reported at all carry over unchanged.
//
// Which commands a fork execs is tailCommands' answer, the one the body's
// inbox already uses. bash keeps the fork in more places than that — `{ K; }
// &` and `if …; then K; fi &` are K's notice there, where ksh93 reports the
// job — which is the exec-the-last-command split #7252 is about, and those
// rows are left as they were.

// tailsOfABody is the commands a fork running body would exec.
func tailsOfABody(body syntax.Command) map[*syntax.SimpleCmd]bool {
	tails := map[*syntax.SimpleCmd]bool{}
	if body != nil {
		tailCommand(body, tails)
	}
	return tails
}

// enterACallInAJob is called as a function is entered: inside a job's body, a
// call the fork would have exec'd makes its body's own tails the ones a fork
// would exec, and any other call has none. The returned func restores the
// caller's.
//
// A function declared `name()` is followed only in the dialects that exec
// into one; one declared with the `function` keyword is followed in every
// dialect measured. See Semantics.AJobsTailCallFollowsIntoAParenFunction.
func (r *Runner) enterACallInAJob(fn *syntax.FuncDecl) func() {
	saved := r.jobTails
	if saved == nil {
		return func() {}
	}
	if saved[r.runningSimple] && fn.HasBody() && (fn.Keyword || r.ask(r.sem().AJobsTailCallFollowsIntoAParenFunction,
		"a job's tail call into a function declared name() being exec'd")) {
		r.jobTails = tailsOfABody(fn.Body())
	} else {
		r.jobTails = map[*syntax.SimpleCmd]bool{}
	}
	return func() { r.jobTails = saved }
}

// enterACallInAnElement is enterACallInAJob for a pipeline element whose fork
// execs its tail: a tail call into a function the fork would follow makes the
// body's tails the element's, and any other call has none. A function
// declared `name()` is followed where a job's tail call into one is. See
// Semantics.APipelineElementExecsItsTail.
func (r *Runner) enterACallInAnElement(fn *syntax.FuncDecl) func() {
	saved := r.elementTails
	if saved == nil {
		return func() {}
	}
	if saved[r.runningSimple] && fn.HasBody() && (fn.Keyword || r.ask(r.sem().AJobsTailCallFollowsIntoAParenFunction,
		"a job's tail call into a function declared name() being exec'd")) {
		r.elementTails = tailsOfABody(fn.Body())
	} else {
		r.elementTails = map[*syntax.SimpleCmd]bool{}
	}
	return func() { r.elementTails = saved }
}

// reportAProgramTheJobRan writes the notice for a program a job's body ran
// and a signal killed, where the program was not the job. sig is the signal
// that ended it, or 0.
func (r *Runner) reportAProgramTheJobRan(sig syscall.Signal, pid int) {
	if sig == 0 || r.jobTails == nil || r.jobTails[r.runningSimple] || quietSignal(sig) {
		return
	}
	// A pipeline's elements are each a process of the job, and a body that
	// has become its program is the job: either way the death is the job's.
	if r.inbox == nil || r.inbox.isTheProgram() {
		return
	}
	r.reportKilled(sig, pid)
	r.killedNoticed = true
}
