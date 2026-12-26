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
// tell the moments apart, the arrival waits for the next command as it always
// did, and the axis is never asked.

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
func (r *Runner) noteACopysArrival(c *syntax.Subshell) {
	if !r.aCopysArrivalWaits() {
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
