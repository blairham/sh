// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"
	"syscall"
)

// A fatal signal the shell sends itself with an EXIT trap standing to run for
// it, and the `$?` that trap reads.
//
// Every shell with no EXIT trap to run, and zsh, dash and BusyBox ash with
// one, dies of `kill -TERM $$` as it sends. The two that run the trap on a
// death have caught the signal instead, and that changes what `kill` is: it
// finishes, sending to the operands after `$$` and complaining about the ones
// it cannot, and the shell dies afterwards. Measured 2026-10-30, each shell in
// a process group of its own, `trap 'echo "bye $?"' EXIT; (exit 7)` and then
// the line on the left:
//
//	                                bash 5.3   bash 3.2   ksh93
//	kill -TERM $$                   bye 0      bye 0      bye 7
//	! kill -TERM $$                 bye 1      bye 1      bye 7
//	kill -TERM $$ && echo and       bye 0      bye 0      bye 7
//	false; kill -TERM $$            bye 0      bye 0      bye 1
//	! { kill -TERM $$; }            bye 1      bye 1      bye 7
//	! { kill -TERM $$; echo in; }   bye 0      bye 0      bye 7
//	f() { (exit 7); kill …; }; f    bye 0      bye 0      bye 271
//	(kill -TERM $$)                 bye 7      bye 7      bye 271
//	x=$(kill -TERM $$)              bye 7      bye 7      bye 271
//	true && (kill -TERM $$)         bye 0      bye 0      bye 271
//	kill -TERM $$ 99999999          bye 0      bye 0      bye 7, both with the complaint
//
// with HUP and USR1 the same as TERM, bash called `sh` the same as bash, and
// nothing after the `kill` run in any row. This shell wrote `bye 143` in every
// one, the death's own status, which no reference shows.
//
// bash takes the death at its next command, the way it takes a signal from
// another process: whatever `kill` and the `!` around it left is what the
// trap reads, and in `! { kill; echo in; }` the next command is `echo in`, so
// the outer `!` never comes. ksh93 takes it as `kill` returns, before kill's
// status is recorded, so the trap reads what the shell held as `kill` ran:
// the status before it, or a substitution's in its operands. That is
// Semantics.SelfAimedDeathIsTakenAtTheNextCommand.
//
// A copy that sends it — a `( … )`, a `$( … )`, a pipeline element — is the
// same question, because in bash the copy is a process of its own and the
// shell above it is waiting: it stops waiting, and reads what it held before
// the command that made the copy. ksh93 runs the copy in its own process, so
// the signal ends the copy at 271, and that is the status the shell holds
// when it takes the death.
//
// And inside a function ksh93 reads 271 whichever way the death came — the
// shell's own `kill`, a copy's, or `/bin/kill` from another process — where
// bash reads what it read at the top. That is
// Semantics.DeathInAFunctionEndsTheCallAsKilled.
//
// bash 5.3 also takes the death as a text it reads ends — an `eval` string,
// a `.` file, a `mapfile -C` callback, a trap action — before the status goes
// back to the command that read it, so `! eval 'kill -TERM $$'` is `bye 0`
// and `! eval '! kill -TERM $$'` is `bye 1`, where `f() { kill -TERM $$; };
// ! f` is `bye 1`: the function's body is not a text read again. bash 3.2
// waits for the next command, `bye 1` and `bye 0`, and is not modeled.
// Measured 2026-12-26, bash 5.3.20 and 3.2.57, `-c`, a script file and
// standard input alike. In ksh93 a `.` file changes the status the trap
// reads: see Runner.deathInASourcedFileShows (#7146).

// heldDeath is a fatal signal the shell sent itself and has not yet taken.
type heldDeath struct {
	name string
	sig  syscall.Signal
}

// exitTrapRunsOnThisDeath reports whether a fatal signal by this name would
// run the shell's EXIT trap rather than end it where it lands: there is a
// trap, the signal can be caught and has a name, the dialect runs the trap on
// a death, and it is not the SEGV the dialect leaves to kill where it lands.
//
// A trap a `function name { … }` call holds counts as one standing: the call
// took it with the caller's table, the death unwinds the call, and the trap
// comes back for Runner.Finish to run. Not counting it showed the trap what
// the shell held in place of 258 after an INT from outside, and let `kill
// -INT $$` in the body kill the shell as it returned, before the trap could
// read anything but 130 (#7569).
//
// Read and not asked, as the front end's watch reads it: an unanswered axis is
// asked where the trap would run, and here it is no, which keeps the death
// where it was.
func (r *Runner) exitTrapRunsOnThisDeath(name string, sig syscall.Signal) bool {
	return (r.exitTrap != nil || r.exitTrapsHeldByCalls > 0) && name != "" && catchableSignal(sig) &&
		r.sem().ExitTrapRunsOnSignalDeath == Yes && !r.segvEndsTheShellWhereItLands(name)
}

// holdTheSelfAimedDeath keeps a fatal signal the shell at the top just sent
// itself for the shell to take later, where its EXIT trap stands to run on
// it, and reports whether it did. A second one changes nothing: a process
// killed twice died of the first.
//
// Or where it would end a `function name { … }` call rather than the shell,
// which has caught it as surely: `kill` finishes there too. See
// keywordcalldeath.go.
//
// Not inside the EXIT trap itself, where a fatal signal is a second death and
// ends the shell, or the trap, at once. See exittrapdeath.go.
func (r *Runner) holdTheSelfAimedDeath(name string, sig syscall.Signal) bool {
	if r.inSubshell || r.inExitTrap ||
		!r.exitTrapRunsOnThisDeath(name, sig) && !r.aDeathWouldEndAKeywordCall(name, sig) {
		return false
	}
	if r.selfAimedDeath.sig == 0 {
		r.selfAimedDeath = heldDeath{name: name, sig: sig}
	}
	return true
}

// takeTheSelfAimedDeathAsKillReturns takes a death `kill` has just held, in
// the dialect that takes it there, and reports whether it did. The trap reads
// what the shell held as `kill` ran — kill's own status is never recorded —
// which is the status before it, or a substitution's in its operands:
// `(exit 7); kill -TERM $(exit 4) $$` is `bye 4` in ksh93, measured
// 2026-10-30.
func (r *Runner) takeTheSelfAimedDeathAsKillReturns() bool {
	if r.selfAimedDeath.sig == 0 || r.ask(r.sem().SelfAimedDeathIsTakenAtTheNextCommand,
		"where a fatal signal the shell sent itself is taken") {
		return false
	}
	return r.takeTheSelfAimedDeath()
}

// takeTheSelfAimedDeath takes a held death — at the next command, where the
// input runs out before one, or as `kill` returns — and reports whether the
// shell is stopping. The trap reads what the shell holds there.
func (r *Runner) takeTheSelfAimedDeath() bool {
	d := r.selfAimedDeath
	if d.sig == 0 {
		return false
	}
	r.selfAimedDeath = heldDeath{}
	shown := r.status
	if d.sig == syscall.SIGINT && r.sem().SelfSentInterruptShowsItsDeath == Yes {
		// The status of a command the interrupt killed, in the one column
		// that reads it so. See Semantics.SelfSentInterruptShowsItsDeath.
		shown = r.signalDeathStatus(d.sig)
	}
	r.signalDeath(d.name, d.sig)
	r.showTheExitTrapOf(shown, d.name, d.sig, deathLanded{selfAimed: true})
	return r.ctl != controlNone
}

// copysSelfAimedDeathShows is the status the EXIT trap reads for a death a
// copy's `kill` sent the shell: in the dialect that takes the shell's own at
// the next command, what the shell held when it made the copy, and otherwise
// what it holds now that the copy is done.
//
// Except, in the dialect that takes the shell's own as `kill` returns, where
// the copy is a `( … )` it ran in its own process with `set -e` live and not
// suppressed around it: there the copy's `kill` is taken as the shell's own
// is, and the trap reads what the copy held as its `kill` ran, wherever the
// copy stands — at the top, in a function, a `.` file or an `eval` — unless
// the signal is INT. asKillRan says that is what shown is, which nothing
// around the copy then changes.
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, five runs each, all
// identical, `trap 'echo "bye $?"' EXIT` in front of each line, kc1 a `.`
// file holding `! true; (kill -TERM $$)`:
//
//	set -e; ! true; (kill -TERM $$); echo after     bye 1, killed by TERM
//	! true; (kill -TERM $$); echo after             bye 271, killed by TERM
//	set -e; ! true; (true; kill -TERM $$)           bye 0
//	set -e; (! true; kill -TERM $$)                 bye 1
//	set -e; (kill -TERM $(exit 4) $$)               bye 4
//	set -e; ! true; (set +e; kill -TERM $$)         bye 0
//	set -e; ! true; ( (kill -TERM $$) )             bye 1
//	set -e; ! true; : | (kill -TERM $$)             bye 0
//	set -e; g() { ! true; (kill -TERM $$); }; g     bye 1
//	set -e; . ./kc1   and   set -e; eval ". ./kc1"  bye 1
//	set -e; ! true; (kill -HUP $$), or USR1         bye 1, killed by it
//	set -e; ! true; (kill -INT $$)                  bye 258, killed by INT
//	set -e; if (kill -TERM $$); then :; fi          bye 271
//	set -e; ! (kill -TERM $$), or `(…) && :`        bye 271
//	! true; (set -e; kill -TERM $$)                 bye 271
//	set -e; ! true; x=$(kill -TERM $$)              bye 271
//	set -e; ! true; (kill -TERM $$) | cat           bye 0, as without set -e
//
// So with the copy held at `! true; (kill -TERM $$)`, `set -e` on against
// off says `set -e` live around the copy decides, and with `set -e` held on,
// `(true; kill)` against `(! true; kill)` says the copy's own status at the
// `kill` is what is read. Nothing after the copy runs in any row. bash 5.3
// reads `bye 1` in the first three rows whatever `set -e` says; zsh and dash
// run no EXIT trap on the death (#7762).
func (r *Runner) copysSelfAimedDeathShows(d sharedDeath) (shown int, asKillRan bool) {
	if !r.exitTrapRunsOnThisDeath(d.name, d.sig) {
		return r.status, false
	}
	if !r.ask(r.sem().SelfAimedDeathIsTakenAtTheNextCommand,
		"where a fatal signal the shell sent itself is taken") {
		if d.underErrexit && d.sig != syscall.SIGINT {
			return d.copyHeld, true
		}
		return r.status, false
	}
	return d.holding, false
}

// showTheExitTrap records shown as the status the EXIT trap reads for the
// death the shell has just taken — or, inside a function in the dialect
// where the death ends the call as killed, the status of a command killed by
// the signal. See Semantics.DeathInAFunctionEndsTheCallAsKilled.
//
// Nothing where the shell did not die: an orderly hangup leaves at its own
// status, and the trap reads that.
func (r *Runner) showTheExitTrap(shown int, name string, sig syscall.Signal) {
	r.showTheExitTrapOf(shown, name, sig, deathLanded{})
}

// deathLanded is how a death the shell is taking reached it, for the status
// its EXIT trap reads.
type deathLanded struct {
	// fromOutside is a signal from another process: an INT from there
	// passes the POSIX-form calls in the dialect where only a `function name
	// { … }` call ends as killed. See Semantics.OutsideInterruptPassesAPosixCall.
	fromOutside bool
	// gaveUpAWait is a death that landed while the shell waited for a
	// program, which a `.` file shows as a call would. See
	// Runner.deathInASourcedFileShows.
	gaveUpAWait bool
	// selfAimed is a death the shell's own `kill` sent it, taken where it
	// was held, which `set -e` can turn into an exit. See
	// Runner.deathUnderErrexitShows.
	selfAimed bool
	// asTheCopysKillRan is a death a copy's `kill` sent the shell, taken
	// as the copy's `kill` returned, which nothing around the copy changes.
	// See Runner.copysSelfAimedDeathShows.
	asTheCopysKillRan bool
}

// showTheExitTrapOf is showTheExitTrap told how the death landed.
func (r *Runner) showTheExitTrapOf(shown int, name string, sig syscall.Signal, how deathLanded) {
	if !r.diedOfItsOwnSignal() {
		return
	}
	// What a `function name { … }` call the death ends shows its own EXIT
	// trap, before the rule below. See keywordcalldeath.go.
	r.deathTaken.held = shown
	if !r.exitTrapRunsOnThisDeath(name, sig) || how.asTheCopysKillRan {
		r.exitTrapShownStatus = &shown
		return
	}
	// A `.` file outside the trap action running, if one is, decides before
	// the action does. See Runner.deathInATrapActionShows.
	outside, inside, inAction := r.evalContexts, []EvalContext(nil), r.trapAction.base > 0
	if inAction {
		outside, inside = r.evalContexts[:r.trapAction.base-1], r.evalContexts[r.trapAction.base:]
	}
	sourced, bare := sourcedFileStandsIn(outside)
	if (sourced || inAction || r.insideAFunctionCall()) && r.ask(r.sem().DeathInAFunctionEndsTheCallAsKilled,
		"the `$?` the EXIT trap reads after a death inside a function") {
		switch {
		case inAction && r.trapAction.err && deathReadsWhatTheActionBeganWith(sig, inside):
			// Not a death once the ERR action ends, wherever the action
			// stands. See Runner.endTheErrActionOnADeath.
			r.trapAction.endsOnTheDeath = true
			shown = r.errActionDeathShows(sig, inside)
		case how.selfAimed && !inAction && r.errexit && r.tested == 0:
			var exits bool
			if shown, exits = r.deathUnderErrexitShows(sig, r.evalContexts); exits {
				// `set -e` stops the shell with the number, not the death.
				r.exitForTheDeath()
				return
			}
		case sourced:
			shown = r.deathInASourcedFileShows(sig, bare, how.gaveUpAWait)
		case inAction:
			shown = r.deathInATrapActionShows(sig, inside)
		case !r.outsideInterruptPassesTheCalls(sig, how.fromOutside):
			shown = r.signalDeathStatus(sig)
		}
	}
	r.exitTrapShownStatus = &shown
}

// trapActionFrame is a trap action other than EXIT's that is running: where
// it stands on the stack of what the shell is inside, one past its own entry,
// and the status it began with. Zero where none is. err says the action is
// ERR's, endsOnTheDeath that a death taken inside it ends it rather than the
// shell, and exitsOnTheDeath that `set -e` then stops the shell with an exit
// rather than the death. See Runner.endTheErrActionOnADeath.
type trapActionFrame struct {
	base            int
	began           int
	err             bool
	endsOnTheDeath  bool
	exitsOnTheDeath bool
}

// enterTrapAction records the trap action for cond whose entry has just gone
// on the stack of what the shell is inside, and returns what puts the one
// around it back.
func (r *Runner) enterTrapAction(cond string) func() {
	outer := r.trapAction
	r.trapAction = trapActionFrame{base: len(r.evalContexts), began: r.status, err: cond == "ERR"}
	return func() { r.trapAction = outer }
}

// deathInATrapActionShows is the status the EXIT trap reads for a death that
// landed while a trap action ran, in the dialect where a death inside a
// function ends the call as killed, with no `.` file outside the action:
// inside holds what the action has entered since it began. The action is a
// call there, so it shows the status of a command killed by the signal — but
// where it has called a function or read a `.` file of its own, or the signal
// is INT, it shows the status the action began with.
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, `trap 'echo "bye $?"'
// EXIT; (exit 7)` in front of each line, f a function and file a `.` file:
//
//	trap 'kill -TERM $$' USR1; kill -USR1 $$                bye 271
//	trap '(exit 4); kill -TERM $$' USR1; kill -USR1 $$      bye 271
//	trap 'kill -TERM $$' ERR; (exit 5)                      bye 271
//	trap 'kill -HUP $$' ERR; (exit 5)                       bye 257
//	trap 'eval "kill -TERM \$\$"' USR1; kill -USR1 $$       bye 271
//	trap '(kill -TERM $$)' USR1, or '/bin/kill -TERM $$'    bye 271
//	trap 'kill -INT $$' ERR; (exit 5)                       bye 5
//	trap 'f' ERR, f running `kill -TERM $$` or HUP          bye 5
//	trap '. ./file' ERR, the file running `kill -TERM $$`   bye 5
//	trap 'eval ". ./file"' USR1; kill -USR1 $$              bye 0
//	f() { kill -USR1 $$; :; }; trap 'f2' USR1; f            bye 0
//	f() { kill -USR1 $$; :; }; trap 'kill -INT $$' USR1; f  bye 0
//
// and TERM from another process half a second in: `bye 271` where an ERR
// action runs `/bin/sleep 3` or a busy loop, `bye 5` where it calls a
// function or reads a file running the loop. So what the action entered
// decides, not the call around it: the last two rows are inside a function,
// which on its own shows 271 for TERM and 258 for INT. A `.` file the action
// runs in decides first — `trap 'kill -TERM $$' USR1; . ./file`, the file
// sending USR1, is `bye 15` and with `eval '. ./file'` `bye 271`, as
// Runner.deathInASourcedFileShows reads them, and INT there is `bye 2` and
// `bye 258` (#7730).
//
// In an ERR action those same shapes are not a death at all: the action ends
// and the shell goes on, a `.` file around it or not. See
// Runner.endTheErrActionOnADeath.
func (r *Runner) deathInATrapActionShows(sig syscall.Signal, inside []EvalContext) int {
	if deathReadsWhatTheActionBeganWith(sig, inside) {
		return r.trapAction.began
	}
	return r.signalDeathStatus(sig)
}

// deathReadsWhatTheActionBeganWith reports whether a death by sig inside a
// trap action that has entered inside is one of the shapes that read the
// status the action began with: INT, or a function or a `.` file the action
// entered. See Runner.deathInATrapActionShows.
func deathReadsWhatTheActionBeganWith(sig syscall.Signal, inside []EvalContext) bool {
	return sig == syscall.SIGINT || slices.ContainsFunc(inside, func(c EvalContext) bool {
		return c == EvalContextFunctionBody || c == EvalContextSourcedFile
	})
}

// endTheErrActionOnADeath is the boundary at the end of an ERR action, in the
// dialect where a death inside a function ends the call as killed: where a
// death the shell caught landed in the action in a shape that reads the
// status the action began with — inside a function or a `.` file the action
// entered, or by INT — the action ends there, the shell stops dying, and the
// command that failed goes on as after any ERR action.
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and standard
// input alike, `trap 'echo "bye $?"' EXIT` in front of each line, g a
// function running `kill -TERM $$` and file a `.` file running the same:
//
//	trap g ERR; false; echo "after $?"                      after 1, bye 0, exit 0
//	trap 'g; echo in' ERR, g writing after its kill         after 1, bye 0, exit 0
//	trap '. ./file' ERR; false; echo "after $?"             after 1, bye 0, exit 0
//	trap 'kill -INT $$; echo in' ERR; false; echo …         after 1, bye 0, exit 0
//	trap g ERR; h() { false; echo "inh $?"; }; h; echo …    inh 1, after 0, bye 0
//	trap g ERR; (exit 5)                                    bye 5, exit 5
//	trap 'kill -TERM $$' ERR; false; echo …                 bye 271, killed by TERM
//	trap g USR1; kill -USR1 $$; echo …                      bye 0, killed by TERM
//	trap 'kill -INT $$' USR1; kill -USR1 $$; echo …         bye 0, killed by INT
//
// with nothing after the kill in the action or in g run, and TERM from
// another process while an ERR action calls a function looping in builtins
// the same as the first row. So the trap's condition decides, ERR against a
// signal's, for the one action g. With no EXIT trap ever set the shell dies
// of TERM in every row: it has caught nothing. bash 5.3 dies in every row
// (#7749).
//
// Under `set -e` the action still ends there, and `set -e` then stops the
// shell for the failure with the status the death left: where the death
// reads as a call killed, the shell dies of the signal, and where it ends a
// `.` file, the shell exits with the signal's number. See
// Runner.errActionDeathShows (#7757).
func (r *Runner) endTheErrActionOnADeath() {
	if !r.trapAction.endsOnTheDeath || r.killedBySig == 0 ||
		r.ctl != controlExit || r.inSubshell {
		return
	}
	if !r.errexit {
		r.stopDying()
		return
	}
	if r.trapAction.exitsOnTheDeath {
		r.exitForTheDeath()
	}
}

// exitForTheDeath turns the death the shell is unwinding for into `set -e`
// stopping it with the signal's number: an exit, not killed. See
// Runner.deathUnderErrexitShows.
func (r *Runner) exitForTheDeath() {
	sig := r.killedBySig
	r.stopDying()
	r.ctl, r.abandon, r.errexitStopped = controlExit, abandonRequested, true
	r.status = int(sig)
}

// errActionDeathShows is the status the EXIT trap reads for a death that ends
// an ERR action, as Runner.endTheErrActionOnADeath ends it. With `set -e` off
// the shell goes on, and the action's status is the one it began with. With
// it on the shell stops for the failure, and the innermost text the death
// landed in decides: a function the action entered reads as a call killed,
// 256 plus the signal, and the shell dies of it; a `.` file reads as the
// signal's bare number, and the shell exits with it, not killed — unless the
// signal is INT, which reads as killed wherever it lands.
//
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and standard
// input alike, `trap 'echo "bye $?"' EXIT; set -e` in front of each line, g a
// function running `kill -TERM $$`, k a `.` file running the same, ki and ku
// files sending INT and USR1, and kg a file calling g:
//
//	trap g ERR; (exit 5)                     bye 271, killed by TERM
//	g sending HUP, USR1 (30 on macOS)        bye 257, bye 286, killed
//	trap '. ./k' ERR; (exit 5)               bye 15, exit 15
//	trap 'eval ". ./k"' ERR; (exit 5)        bye 15, exit 15
//	trap '. ./ku' ERR; (exit 5)              bye 30, exit 30
//	trap '. ./kg' ERR; (exit 5)              bye 271, killed by TERM
//	g() { . ./k; }; trap g ERR; (exit 5)     bye 15, exit 15
//	trap '. ./ki' ERR; (exit 5)              bye 258, killed by INT
//	trap 'kill -INT $$' ERR; (exit 5)        bye 258, killed by INT
//
// and the same where the failure is `false` with more script after it, or
// inside a function. So with the signal held at TERM, `. ./k` against
// `. ./kg` says the innermost text decides, and with the text held at a `.`
// file, `. ./k` against `. ./ki` says INT does. `set -e` turned on in the
// action stops the shell the same way; turned off there, the shell goes on.
// bash 5.3 dies with `bye 0` in every row.
func (r *Runner) errActionDeathShows(sig syscall.Signal, inside []EvalContext) int {
	r.trapAction.exitsOnTheDeath = false
	if !r.errexit {
		return r.trapAction.began
	}
	shown, exits := r.deathUnderErrexitShows(sig, inside)
	r.trapAction.exitsOnTheDeath = exits
	return shown
}

// deathUnderErrexitShows is what a death the shell takes with `set -e` live
// shows, and whether `set -e` then stops the shell with an exit rather than
// the death: the innermost function body or `.` file among contexts decides,
// an `eval` text between them not counted. A `.` file reads as the signal's
// bare number and the shell exits with it, unless the signal is INT; a
// function, or INT, reads as a call killed, 256 plus the signal, and the
// shell dies of it.
//
// The rule for a death that ends an ERR action (Runner.errActionDeathShows),
// and for one the shell's own `kill` sends it outside any trap action.
// Measured 2026-12-26 on ksh93u+ 2012-08-01, `-c`, a script file and
// standard input alike, `trap 'echo "bye $?"' EXIT; set -e` in front of each
// line, k a file running `kill -TERM $$`, ki and ku files sending INT and
// USR1, kg a file calling `g() { kill -TERM $$; }`, five runs each:
//
//	. ./k; echo after                bye 15, exit 15
//	. ./ku                           bye 30, exit 30 (USR1 on macOS)
//	. ./ki                           bye 258, killed by INT
//	eval '. ./k'                     bye 15, exit 15
//	f() { eval '. ./k'; }; f         bye 15, exit 15
//	g() { . ./k; }; g                bye 15, exit 15
//	. ./kg                           bye 271, killed by TERM
//	g                                bye 271, killed by TERM
//
// So with the signal held at TERM, `. ./k` against `. ./kg` says the
// innermost text decides, and with the text held at a file, `. ./k` against
// `. ./ki` says INT does. `set -e` turned on in the file before the kill
// exits; turned off there, or suppressed around the `.` (`if`, `||`, `!`),
// the shell dies as without it, bye 15. `trap : EXIT` exits too; with no
// EXIT trap the shell is killed. A death another process or a copy sends is
// not this rule: ksh93 answers those by where the signal lands, run to run
// (#7760). bash 5.3 dies with `bye 0` in every row.
func (r *Runner) deathUnderErrexitShows(sig syscall.Signal, contexts []EvalContext) (shown int, exits bool) {
	if sig != syscall.SIGINT && innermostCallIsAFile(contexts) {
		return int(sig), true
	}
	return r.signalDeathStatus(sig), false
}

// innermostCallIsAFile reports whether the last function body or `.` file
// among contexts is a `.` file: an `eval` text between them is not counted.
func innermostCallIsAFile(contexts []EvalContext) bool {
	for i := len(contexts) - 1; i >= 0; i-- {
		switch contexts[i] {
		case EvalContextSourcedFile:
			return true
		case EvalContextFunctionBody:
			return false
		}
	}
	return false
}

// stopDying takes back the death the shell is unwinding for, at a boundary
// the dialect ends it at: nothing is left to raise, the unwinding stops, and
// a death from outside that was handed over is the last one rather than the
// only one. The caller settles `$?`.
func (r *Runner) stopDying() {
	r.killedBy, r.killedBySig, r.stoppedBySignal = "", 0, false
	r.ctl = controlNone
	r.exitTrapShownStatus = nil
	r.reopenTheHandover()
}

// sourcedFileStandsIn reports whether a `.` file is among contexts, and
// whether one of those stands outside every `eval` text — bare, the `.` met
// first going in from the top.
func sourcedFileStandsIn(contexts []EvalContext) (sourced, bare bool) {
	evalOutside := false
	for _, c := range contexts {
		switch c {
		case EvalContextEval:
			evalOutside = true
		case EvalContextSourcedFile:
			if !sourced {
				sourced, bare = true, !evalOutside
			}
		}
	}
	return sourced, bare
}

// deathInASourcedFileShows is the status the EXIT trap reads for a death
// that landed while a `.` file ran, in the dialect where a death inside a
// function ends the call as killed. The file is a call there too, and one
// that no `eval` text encloses shows the bare signal number, unless the death
// landed while the shell waited for a program. Measured 2026-12-26 on ksh93u+
// 2012-08-01, `trap 'echo "bye $?"' EXIT; (exit 7)` in front of each line,
// the file holding `kill -TERM $$`:
//
//	. ./file, or `false` before the kill in it        bye 15
//	the same with HUP, USR2 (31 on macOS), INT         bye 1, bye 31, bye 2
//	f() { . ./file; }; f    and   . ./g, g: eval '. ./file'    bye 15
//	eval '. ./file'         and   f() { eval '. ./file'; }; f  bye 271
//	eval 'kill -TERM $$'                               bye 7, no file standing
//	f() { kill -TERM $$; }; f                          bye 271, no file standing
//
// and TERM from another process half a second in, after a `&` has left 0:
// `bye 15` where the file runs `while :; do :; done`, `bye 271` where it runs
// `/bin/sleep 3` or `/bin/kill -TERM $$`, and `bye 271` for `eval '. ./f'`
// with the loop. An INT from another process does not pass the file the way
// it passes a POSIX-form call: `eval '. ./f'` with the loop is `bye 258`
// where `f() { while :; do :; done; }; f` is `bye 0`. So the outermost text
// decides: a `.` file outside every `eval` shows the number, and one an
// `eval` encloses shows 256 plus it (#7146).
func (r *Runner) deathInASourcedFileShows(sig syscall.Signal, bare, gaveUpAWait bool) int {
	if bare && !gaveUpAWait {
		return int(sig)
	}
	return r.signalDeathStatus(sig)
}

// outsideInterruptPassesTheCalls reports whether an INT from another process
// leaves the trap what the shell held although a function is running: no
// `function name { … }` call is standing, only POSIX-form ones, and the
// dialect counts the first kind alone. Asked only once a death inside a
// function would otherwise show as killed.
func (r *Runner) outsideInterruptPassesTheCalls(sig syscall.Signal, fromOutside bool) bool {
	return fromOutside && sig == syscall.SIGINT && r.keywordCalls == 0 &&
		r.ask(r.sem().OutsideInterruptPassesAPosixCall,
			"the `$?` the EXIT trap reads after an INT from outside in a POSIX-form call")
}
