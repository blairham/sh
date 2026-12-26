// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// The shell's last command, carried into a `function name { … }` body.
//
// In the dialect that puts nothing back for the last command of a `-c` string
// (tailPutsNothingBack), a `function name { … }` call that is that last
// command runs its body as the last, where a POSIX-form call does not.
// Measured 2026-12-26 on ksh93u+ 2012-08-01 under `-c`, five runs each, all
// identical:
//
//	function f { { exec {v}</dev/null; echo $v; } 2>/dev/null; }; f   10
//	f() { { exec {v}</dev/null; echo $v; } 2>/dev/null; }; f          11
//	function g { (exit 271); }; g                                     exit 143
//	g() { (exit 271); }; g                                            killed by TERM
//
// so the keyword decides, as it decides whether the call has a trap table of
// its own (see localtraps.go). This shell read 11 and died of TERM for both
// spellings.
//
// And that table is what makes the reach visible to an EXIT trap. A `( … )`
// that is the shell's last command and has no EXIT trap to come back to is
// where the shell ends, and inside the call the table standing is the call's,
// which holds none: the shell ends there, and the caller's EXIT trap, set
// aside in the table the call displaced, never comes back to run. The same
// day, `trap 'echo "bye $?"' EXIT` in front of each line, `-c`:
//
//	function g { (exit 3); }; g                          nothing, exit 3
//	function g { ! true; (kill -TERM $$); }; g           nothing, killed by TERM
//	function g { (exit 3) >/dev/null; }, { (exit 3); },
//	if :; then (exit 3); fi, true && (exit 3),
//	case x in x) (exit 3);; esac, or : | (exit 3)        nothing, exit 3
//	… g as `if :; then g; fi`, `{ g; }`, `true && g`,
//	case, `g >/dev/null`, `function h { g; }; h`,
//	`eval g`, or g's body `eval "(exit 3)"`              nothing, exit 3
//	… trap 'echo u' USR1 in g or before the call         nothing, exit 3
//	… trap "echo e \$?" ERR before the call              nothing, exit 3
//	… trap 'echo g' EXIT; trap - EXIT in g first         nothing, exit 3
//	function g { trap '' EXIT; (exit 3); }; g            bye 3
//	function g { trap 'echo g $?' EXIT; (exit 3); }; g   g 3, bye 3
//	g() { (exit 3); }; g                                 bye 3
//	function g { (exit 3); }; h() { g; }; h              bye 3
//	function g { (exit 3); :; }, (exit 3) | cat,
//	(exit 3) & wait, or for i in 1; do (exit 3); done    bye 3 (0 for the last two)
//	… g; echo after, ! g, g && :, for i in 1; do g; done bye, as for any call
//	any row above from a script file or standard input   bye 3, or the death
//
// So the call's table holding an EXIT trap — even an ignored one — is what
// keeps the shell from ending inside it, as an EXIT trap at the top keeps
// parentheses from ending on their status there (see
// tailParensEndOnTheirSignal). This shell ran the trap in every row. bash
// 5.3.20 runs it in every row too (bye 3, and bye 1 for the TERM row), zsh
// 5.9.3 writes bye 3 and runs no trap on the death, and dash has no keyword
// call; none of them gives a call a table of its own (#7764).
//
// An `eval` that is the last command already runs its text as the last (see
// runSourcedText), so a call or parentheses reached through one follow.

// handTheTailToAKeywordBody makes the body of fn, a call that is about to run,
// the shell's last, where the call is and the dialect puts nothing back for
// it; and answers what puts the tail back.
func (r *Runner) handTheTailToAKeywordBody(fn *syntax.FuncDecl) func() {
	if !fn.Keyword || !r.tailPutsNothingBack(r.runningSimple) {
		return func() {}
	}
	return r.handTailToPutNothingBack(fn.Body(), nil)
}

// endTheShellAtATailCopy ends the shell where a `( … )` that is its last
// command has just ended, inside a `function name { … }` call whose own table
// holds no EXIT trap: the shell stops with the copy's status, or the death it
// is already unwinding for, and the caller's EXIT trap is not put back for it.
// last says the parentheses are the shell's last command — the tail, or the
// last element of the tail pipeline.
func (r *Runner) endTheShellAtATailCopy(last bool) {
	if !last || r.tailInALoop || r.keywordCalls == 0 || r.inSubshell || r.exitTrap != nil {
		return
	}
	r.endedInsideACallsTable = true
	if r.ctl == controlNone {
		r.stopTheShell()
	}
}

// aPipelinesLastElementIsATailCopy reports whether p, a pipeline of several,
// is the shell's last and ends on a `( … )`.
func (r *Runner) aPipelinesLastElementIsATailCopy(p *syntax.Pipeline) bool {
	if r.tailPipe != p || len(p.Cmds) < 2 {
		return false
	}
	_, parens := p.Cmds[len(p.Cmds)-1].(*syntax.Subshell)
	return parens
}
