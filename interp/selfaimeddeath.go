// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "syscall"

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
	r.showTheExitTrap(shown, d.name, d.sig)
	return r.ctl != controlNone
}

// copysSelfAimedDeathShows is the status the EXIT trap reads for a death a
// copy's `kill` sent the shell: in the dialect that takes the shell's own at
// the next command, what the shell held when it made the copy, and otherwise
// what it holds now that the copy is done.
func (r *Runner) copysSelfAimedDeathShows(d sharedDeath) int {
	if !r.exitTrapRunsOnThisDeath(d.name, d.sig) ||
		!r.ask(r.sem().SelfAimedDeathIsTakenAtTheNextCommand,
			"where a fatal signal the shell sent itself is taken") {
		return r.status
	}
	return d.holding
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
}

// showTheExitTrapOf is showTheExitTrap told how the death landed.
func (r *Runner) showTheExitTrapOf(shown int, name string, sig syscall.Signal, how deathLanded) {
	if !r.diedOfItsOwnSignal() {
		return
	}
	// What a `function name { … }` call the death ends shows its own EXIT
	// trap, before the rule below. See keywordcalldeath.go.
	r.deathTaken.held = shown
	if !r.exitTrapRunsOnThisDeath(name, sig) {
		r.exitTrapShownStatus = &shown
		return
	}
	sourced, bare := r.sourcedFileStands()
	if (sourced || r.insideAFunctionCall()) && r.ask(r.sem().DeathInAFunctionEndsTheCallAsKilled,
		"the `$?` the EXIT trap reads after a death inside a function") {
		switch {
		case sourced:
			shown = r.deathInASourcedFileShows(sig, bare, how.gaveUpAWait)
		case !r.outsideInterruptPassesTheCalls(sig, how.fromOutside):
			shown = r.signalDeathStatus(sig)
		}
	}
	r.exitTrapShownStatus = &shown
}

// sourcedFileStands reports whether a `.` file is running, and whether one
// of those stands outside every `eval` text — bare, the `.` met first going
// in from the top.
func (r *Runner) sourcedFileStands() (sourced, bare bool) {
	evalOutside := false
	for _, c := range r.evalContexts {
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
