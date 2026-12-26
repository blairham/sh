// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// A signal a lone `( … )` aims at the shell that made it is answered by that
// shell once the copy is over — and the shells disagree about how far out of
// the commands holding the copy it gets first, which is only visible where a
// redirection stands around the copy and is put back on the way out:
// `{ ( kill -USR1 $$ ); } 2>f` writes the handler into f in three shells and
// past it in two. Semantics.CopysSignalIsAnswered holds the measurements.
//
// So the arrival is followed rather than answered: the copy notes it as it
// ends (noteACopysArrival), every command ending around it is counted
// (endedACommand), and each list of redirections asks, before it is put back,
// whether the shell has reached its answer by then
// (answerACopyBeforeItsRedirectionsGo). Where nothing stands, nothing can
// tell the moments apart for a handler, the arrival waits for the next
// command as it always did, and the axis is never asked. A death is the
// exception: the EXIT trap reads `$?`, which the commands around the copy can
// change before the next command, so the axis is read for it as the copy
// ends (see noteACopysArrival).

// copyWait is the arrival a copy left waiting, and what has ended around it.
type copyWait struct {
	// copy is the `( … )` that left it; nil when nothing is followed.
	copy syntax.Command
	// aCommandEnded says a command holding the copy has ended, and
	// aBodyEnded that one other than a brace group has.
	aCommandEnded, aBodyEnded bool
}

// noteACopysArrival starts following what the copy c left this shell, if it
// left anything. Called inside the copy's own redirections, as it ends.
//
// Except a death the copy left the shell at the top, in the dialect that
// answers a copy inside its own redirections: that is taken here, as the copy
// ends, whether or not a redirection stands. The EXIT trap reads `$?`, and an
// `if`, a `!` or a `while` around the copy changes `$?` before any next
// command. Measured 2026-12-26 on ksh93u+ 2012-08-01, five runs each under
// `-c`, as a script file and on standard input, all identical, `trap 'echo
// "bye $?"' EXIT` in front of each line:
//
//	if (kill -TERM $$); then :; fi             bye 271, killed by TERM
//	if { (kill -TERM $$); }; then :; fi        bye 271
//	(exit 5); if (kill -TERM $$); then :; fi   bye 271
//	! true; ! (kill -TERM $$)                  bye 271
//	while (kill -TERM $$); do :; done          bye 271
//	if (kill -HUP $$); then :; fi, or USR1     bye 257, bye 286, killed by it
//	if (kill -INT $$); then :; fi              bye 258, killed by INT
//	if (kill -TERM $$) 2>/dev/null; then :; fi bye 271
//	(kill -TERM $$); echo after                bye 271
//
// This shell read `bye 0` in the first five rows and in the HUP, USR1 and
// INT ones: the death waited for the next
// command, by which time the `if`, the `!` or the `while` had left its own
// status. With a redirection on the copy it already read 271, the copy
// being answered inside that redirection. So with the copy held, whether the
// compound around it changes `$?` before the next command is what moves this
// shell's answer and never ksh93's: the copy's end decides. bash 5.3.20
// reads what the shell held as it made the copy — bye 0, 1, 0 and 0 for the
// first, fourth, fifth and last rows — which is
// SelfAimedDeathIsTakenAtTheNextCommand; zsh 5.9.3 and dash run no EXIT trap
// on the death (#7764).
func (r *Runner) noteACopysArrival(c *syntax.Subshell) {
	if !r.aCopysArrivalWaits() {
		return
	}
	// Read and not asked: a death is not the place to refuse a script, and
	// an unanswered axis leaves the death to the next command, as before.
	if !r.inSubshell && r.dyingOfASubshellsSignal() &&
		r.sem().CopysSignalIsAnswered == CopysSignalInsideItsRedirections {
		r.takeACopysDeath()
		return
	}
	r.copyWait = copyWait{copy: c}
}

// endedACommand counts c, ending with err, against an arrival being
// followed, and hands err back.
func (r *Runner) endedACommand(c syntax.Command, err error) error {
	if r.copyWait.copy == nil || c == r.copyWait.copy {
		return err
	}
	r.copyWait.aCommandEnded = true
	if _, group := c.(*syntax.Group); !group {
		r.copyWait.aBodyEnded = true
	}
	return err
}

// copysArrivalAwaitsARedirection reports that an arrival is being followed
// and a list of redirections stands that has yet to decide it, so a list's
// end inside them must leave it alone.
func (r *Runner) copysArrivalAwaitsARedirection() bool {
	return r.copyWait.copy != nil && r.redirListsStanding > 0 && r.aCopysArrivalWaits()
}

// answerACopyBeforeItsRedirectionsGo answers the arrival being followed if
// the shell has reached its answer before this list of redirections is put
// back: the copy's own where ofTheCopy, a brace group's where aGroup. Asked
// only where the moments disagree.
func (r *Runner) answerACopyBeforeItsRedirectionsGo(ctx context.Context, ofTheCopy, aGroup bool) {
	w := r.copyWait
	if w.copy == nil {
		return
	}
	if !r.aCopysArrivalWaits() {
		r.copyWait = copyWait{}
		return
	}
	reached := func(m CopysSignalMoment) bool {
		switch m {
		case CopysSignalInsideItsRedirections:
			return true
		case CopysSignalAsItEnds:
			return !ofTheCopy
		case CopysSignalAsABodyEnds:
			return w.aBodyEnded || !ofTheCopy && !aGroup
		case CopysSignalAsACommandEnds:
			return w.aCommandEnded
		}
		return false
	}
	first := reached(CopysSignalInsideItsRedirections)
	answer := first
	for _, m := range []CopysSignalMoment{
		CopysSignalAsItEnds, CopysSignalAsABodyEnds, CopysSignalAsACommandEnds,
	} {
		if reached(m) != first {
			m := r.copysSignalMoment()
			if m == CopysSignalMomentUnspecified {
				r.copyWait = copyWait{}
				return
			}
			answer = reached(m)
			break
		}
	}
	if !answer {
		return
	}
	r.copyWait = copyWait{}
	r.answerCopiesAsTheWaitEnds(ctx, r.status)
}
