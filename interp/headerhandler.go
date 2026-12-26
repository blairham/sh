// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// holdAHeaderHandlerForACommand is called once a compound's word is behind it —
// a `case` subject and the pattern of the arm it matched, or the list a `for`
// or a `select` walks — and marks a handler waiting for a signal a command
// substitution in that word sent the shell as held until a command has run, in
// the dialect that holds it there. See
// Semantics.HandlerForASubstitutionsOwnSignalInACompoundsWordWaitsForACommand.
//
// Only an arrival the shell's own substitution raised: one from another process
// runs where it always ran, between commands. Only the shell itself, for the
// reason runHandlersAsASubstitutionEnds gives.
func (r *Runner) holdAHeaderHandlerForACommand() {
	if r.inSubshell || r.handlerAwaitsACommand {
		return
	}
	s := r.signals
	if s == nil || s.nothingArrived() {
		return
	}
	elsewhere, raised := s.handlersWaitingAsASubstitutionEnds()
	if elsewhere || !raised {
		return
	}
	if !r.ask(r.sem().HandlerForASubstitutionsOwnSignalInACompoundsWordWaitsForACommand,
		"whether the handler of a signal a compound's word sent the shell waits for a command") {
		return
	}
	r.handlerAwaitsACommand = true
}

// runAHeldHeaderHandlerBeforeAPipe runs a held handler before a pipeline of
// more than one element starts: ksh93u+ writes `T c1 c3` for `echo c1 | cat;
// echo c3` as a case body, where a lone `echo c1` there writes `c1 T`.
func (r *Runner) runAHeldHeaderHandlerBeforeAPipe(ctx context.Context, p *syntax.Pipeline) {
	if len(p.Cmds) > 1 {
		r.runAHeldHeaderHandler(ctx)
	}
}

// runAHeldHeaderHandler runs the handler holdAHeaderHandlerForACommand held,
// now that a command has run to its end.
func (r *Runner) runAHeldHeaderHandler(ctx context.Context) {
	if !r.handlerAwaitsACommand {
		return
	}
	r.handlerAwaitsACommand = false
	r.runPendingTraps(ctx)
}
