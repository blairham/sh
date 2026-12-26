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
// inbox already uses, in every dialect but one. bash keeps the fork for a
// program reached through a compound command: `{ K; } &`, `true && K &` and
// `if :; then K; fi &` are K's own notice there, located and naming K, and the
// job then exits at 158; `: | { K; } &` is the same for the last element's
// fork. Measured 2026-12-25 under `-c` on GNU bash 5.3.20, where this shell
// wrote the job's notice naming the whole group for the first three and
// nothing at all for the fourth (#7653). See
// Semantics.AJobsForkRunsACompoundsTailAsAChild and tailsOfAJobsCommand.

// tailsOfABody is the commands a fork running body would exec.
func tailsOfABody(body syntax.Command) map[*syntax.SimpleCmd]bool {
	tails := map[*syntax.SimpleCmd]bool{}
	if body != nil {
		tailCommand(body, tails)
	}
	return tails
}

// runsACompoundsTailAsAChild is Semantics.AJobsForkRunsACompoundsTailAsAChild,
// read directly because it is read for every background job.
func (r *Runner) runsACompoundsTailAsAChild() bool {
	return r.sem().AJobsForkRunsACompoundsTailAsAChild == Yes
}

// tailsOfAJobsBody is the commands the fork running a job whose body is e
// would exec.
func (r *Runner) tailsOfAJobsBody(e syntax.Expr) map[*syntax.SimpleCmd]bool {
	if !r.runsACompoundsTailAsAChild() {
		tails := map[*syntax.SimpleCmd]bool{}
		tailCommands(e, tails)
		return tails
	}
	// Not through the job's own `&&` list: measured, `true && K &` is K's
	// notice and `( true && K ) &` is the job's.
	if p, ok := e.(*syntax.Pipeline); ok && !p.Negated && len(p.Cmds) == 1 {
		return r.tailsOfAJobsCommand(p.Cmds[0])
	}
	return map[*syntax.SimpleCmd]bool{}
}

// tailsOfAJobsCommand is the commands the fork running c as the whole of a
// job, or as the last element of a job's pipeline, would exec. Where a
// compound's tail is a child, that is c itself where c is a program, and the
// end of the list of a c that is parentheses; anything else the fork runs.
func (r *Runner) tailsOfAJobsCommand(c syntax.Command) map[*syntax.SimpleCmd]bool {
	if !r.runsACompoundsTailAsAChild() {
		return tailsOfABody(c)
	}
	tails := map[*syntax.SimpleCmd]bool{}
	switch x := c.(type) {
	case *syntax.SimpleCmd:
		tails[x] = true
	case *syntax.Subshell:
		tailOfAForksOwnList(x.List, tails)
	}
	return tails
}

// tailsOfAFunctionBody is the commands a fork that followed a tail call into
// body would exec. Where a compound's tail is a child, that is the last
// command of the body's own list, through `&&` and `||`, and nothing inside a
// compound command in it: measured, `f() { :; K; }; f &` and `f() { true &&
// K; }; f &` are the job's notice naming `f`, and `f() { { K; }; }; f &` and
// `f() { if :; then K; fi; }; f &` are K's own.
func (r *Runner) tailsOfAFunctionBody(body syntax.Command) map[*syntax.SimpleCmd]bool {
	if !r.runsACompoundsTailAsAChild() {
		return tailsOfABody(body)
	}
	tails := map[*syntax.SimpleCmd]bool{}
	if g, ok := body.(*syntax.Group); ok {
		tailOfAForksOwnList(g.List, tails)
	}
	return tails
}

// tailOfAForksOwnList adds the program list ends on, through `&&` and `||`,
// where it is a program and not a compound command.
func tailOfAForksOwnList(list []*syntax.Stmt, into map[*syntax.SimpleCmd]bool) {
	if len(list) == 0 || list[len(list)-1].Background {
		return
	}
	e := list[len(list)-1].Expr
	for {
		b, ok := e.(*syntax.BinaryExpr)
		if !ok {
			break
		}
		e = b.Y
	}
	if p, ok := e.(*syntax.Pipeline); ok && !p.Negated && len(p.Cmds) == 1 {
		if s, ok := p.Cmds[0].(*syntax.SimpleCmd); ok {
			into[s] = true
		}
	}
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
		r.jobTails = r.tailsOfAFunctionBody(fn.Body())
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
	// Except a program the last element of the job's pipeline ran and did
	// not exec, which jobTails has already ruled on: measured, `: | { K; }
	// &` writes K's notice in bash 5.3.20, and `: | { K; echo y; } &` does in
	// ksh93u+ and dash too.
	if !r.jobsLastElement && (r.inbox == nil || r.inbox.isTheProgram()) {
		return
	}
	r.reportKilled(sig, pid)
	r.killedNoticed = true
}
