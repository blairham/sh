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

// putsNothingBackForTheLastList reports whether the redirection list about to
// be applied is one the dialect never puts back, because it belongs to the
// last command of the shell. Read before the list is applied: by the time it
// ends, a compound command has handed the tail on to its body, and a loop's
// last pass has marked the tail as inside it. See Runner.tailPutsNothingBack.
//
// Only a list with something in it, since a list of nothing leaves the
// streams where they were and the trap's question is never put.
func (r *Runner) putsNothingBackForTheLastList(rs []*syntax.Redirect) bool {
	return len(rs) > 0 && r.listOnTheTail && r.putsNothingBackAtTheTail()
}

// standNothingBack counts a list putsNothingBackForTheLastList said yes to as
// standing, for as long as it stands, and answers what takes it off again.
func (r *Runner) standNothingBack() func() {
	r.nothingBackListsStanding++
	return func() { r.nothingBackListsStanding-- }
}

// runExitTrapUnderTheLastCommandsRedirections fires `trap … EXIT` as the last
// command of a `-c` string ends, with its redirection list still standing, in
// the dialect that never puts that list back. Called by a compound command
// and by a function call as their list would be undone, where
// putsNothingBackForTheLastList said so as it was applied. See
// [Semantics.ExitTrapRunsUnderTheLastCommandsRedirections].
//
// Whatever ended the command: an `exit`, `set -e` firing or `${x?word}` inside
// it unwinds through the lists it was standing under and leaves this one up,
// which is where the trap runs. A signal's death is not measured here.
//
// An `eval`'s text counts, unlike the four constructs
// runExitTrapInsideTheLastCommand is called by: the save rule hands its tail
// on, and nothing put back means nothing put back. A subshell does not,
// because the trap is the shell's and the subshell is not the shell.
func (r *Runner) runExitTrapUnderTheLastCommandsRedirections(ctx context.Context) {
	if r.exitTrap == nil || r.Route != RouteCommandString || r.inSubshell {
		return
	}
	// And only while every list standing is one of those. A builtin's list
	// is put back, and putting it back takes down what was opened under it:
	// `eval '{ :; } >o2' >o` writes T to standard output in ksh93u+, where
	// `eval '{ :; } >o'` writes it into o.
	if r.redirListsStanding != r.nothingBackListsStanding {
		return
	}
	switch r.ctl {
	case controlNone, controlBreak, controlContinue:
	case controlExit:
		// Every stop the script raised and every error the shell gave up
		// over: `{ r=2; } >o` with r read-only writes T into o in ksh93u+.
		// A signal's death leaves the list up there too, but where this
		// shell takes a death is a question of its own, and not asked here.
		if r.killedBySig != 0 {
			return
		}
	default:
		return
	}
	if !r.exitTrapMayRunBeforeTheEnd() {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsUnderTheLastCommandsRedirections,
		"the EXIT trap running under the redirections of a command string's last command") {
		return
	}
	// The trap reads the status the command failed with, not the one from
	// before it that a give-up shows at the end of the shell:
	// `{ : ${q?b}; } >o` writes `st=1` into o where `{ : ${q?b}; }` writes
	// `st=0`. See Semantics.ExitTrapAfterAGiveUpSeesEarlierStatus.
	r.exitTrapUnderTheLastList = true
	defer func() { r.exitTrapUnderTheLastList = false }()
	r.runExitTrapAndGoOnStopping(ctx)
}
