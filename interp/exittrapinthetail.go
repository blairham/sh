// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"

	"github.com/blairham/sh/syntax"
)

// runExitTrapInsideTheLastCommand fires `trap … EXIT` as the last list of a
// `-c` string ends, inside the construct that ran it and under that
// construct's redirections, rather than at the end of the shell once they are
// undone. See [Semantics.ExitTrapRunsInsideTheLastCommand] for the panel.
//
// Called by the four constructs that hand the shell's last command on to a
// list of their own (see unforkedtail.go): a brace group, the branch of an
// `if` that ran, the last pass of a `for` over words, and the arm of a `case`
// that ran. Each calls this once its list is over, so the innermost one is
// where the trap runs and the ones around it find nothing left to run. The
// trap counts as having fired on the construct's own line, at.
//
// Only where the list ended in ordinary flow, or in a `break` or `continue`
// on the last pass, which the yes answers the same way. An `exit`, `set -e`
// and `${x?word}` are stops of their own with axes of their own.
//
// The tail is the `-c` string's last command in the shell itself, so a
// subshell, an `eval`, a sourced file or a pipeline, which hand the tail on
// only to put nothing back (Runner.tailPutsNothingBackOnly), are not asked.
func (r *Runner) runExitTrapInsideTheLastCommand(ctx context.Context, at syntax.Pos) {
	if r.exitTrap == nil || r.Route != RouteCommandString || r.inSubshell ||
		r.tailPutsNothingBackOnly {
		return
	}
	switch r.ctl {
	case controlNone, controlBreak, controlContinue:
	default:
		return
	}
	if !r.exitTrapMayRunBeforeTheEnd() {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsInsideTheLastCommand,
		"the EXIT trap running inside the last command of a command string") {
		return
	}
	r.exitTrapFiredInTheTail = r.lineOf(at)
	defer func() { r.exitTrapFiredInTheTail = 0 }()
	r.runExitTrapAndGoOnStopping(ctx)
}
