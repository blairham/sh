// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"slices"
)

// runExitTrapInsideTheExitingCall fires `trap … EXIT` where `exit` was
// written, rather than leaving it to Runner.Finish once the call it ran in
// has been unwound.
//
// The two orders are the same shell and a different *view*: the body runs
// either way, with the same status and the same output, and what changes is
// what it can see of the call it was fired from — the function's locals, its
// positional parameters, and whatever name the dialect gives the running
// function. See [Semantics.ExitTrapRunsInsideTheExitingCall] for the panel.
//
// Read at `exit` and not at the trap, because `exit` is the whole of what the
// axis is about: a function that falls off its end has returned before the
// shell ends, and every column's trap sees nothing there. Reaching for this
// in Runner.runExitTrap would have no call left to ask about.
//
// Only inside a **function** call. At the top level there is no stack to keep
// up, so the two readings cannot be told apart and the axis must not be
// asked: an unanswered one is a refusal, and refusing `exit` in a shell with
// a trap would be a refusal of the ordinary shape.
//
// A function frame and not any frame, which [Runner.InCall] would have
// answered: a script, a sourced file and a startup file are frames too, and
// `trap … EXIT; exit 3` at the top of a startup file is the ordinary shape
// this must not reach. Reading InCall refused exactly that, in the one
// arrangement where a shell reads a file before it has run anything.
func (r *Runner) runExitTrapInsideTheExitingCall(ctx context.Context) {
	if r.exitTrap == nil || !r.insideAFunctionCall() {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsInsideTheExitingCall,
		"the EXIT trap running inside the call that exited") {
		return
	}
	r.runExitTrapWithTheCallsStanding(ctx)
}

// runExitTrapInsideTheStoppingCall is runExitTrapInsideTheExitingCall for the
// two stops other than `exit` that end the shell from inside a function call:
// `set -e` firing and `${x?word}`. Called by Runner.stmt once the statement
// that raised the stop has been judged, which is the innermost place both
// stops are seen with every call still standing; the first statement to run
// the trap clears it, so the ones the stop unwinds through find nothing. See
// [Semantics.StopInsideACallRunsTheExitTrapInsideIt].
//
// The stop goes on unwinding exactly as it was raised afterwards, unless the
// trap's own body exited: what the constructs it still passes through make of
// `set -e`, and the status the shell leaves with, are that stop's own.
//
// Where `set -e` turns `${x?word}` into an `exit 1` at the word, that comes
// first and reaches the top level too; and where a `set -e` stop has a view
// of its own, that is asked once the first answer is no. See
// [Semantics.ErrexitMakesAnUnsetParameterAnExitAtTheWord] and
// [Semantics.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals].
func (r *Runner) runExitTrapInsideTheStoppingCall(ctx context.Context) {
	if r.ctl != controlExit || r.exitRan {
		return
	}
	atTheWord := r.unsetParameterIsAnExitAtTheWord()
	if r.exitTrap == nil || !r.exitTrapMayRunBeforeTheEnd() {
		return
	}
	inCall := r.insideAFunctionCall()
	switch {
	case atTheWord && inCall:
		r.runExitTrapAndGoOnStoppingWith(ctx, r.runExitTrapWithTheCallsStanding)
		return
	case atTheWord:
		r.runExitTrapAndGoOnStopping(ctx)
		return
	case !r.errexitStopped && r.abandon != abandonParamError:
		return
	case !inCall:
		r.runATopLevelErrexitTrapWhereExitWould(ctx)
		return
	}
	if r.ask(r.sem().StopInsideACallRunsTheExitTrapInsideIt,
		"the EXIT trap running inside the call `set -e` or `${x?word}` stopped") {
		r.runExitTrapAndGoOnStoppingWith(ctx, r.runExitTrapWithTheCallsStanding)
		return
	}
	if !r.errexitStopped || r.errexitTrapWaitsForTheEnd ||
		!r.ask(r.sem().ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals,
			"the EXIT trap of a `set -e` stop in a call seeing its parameters without the calls' locals") {
		return
	}
	if r.errexitTrapWaitsForACommandToEnd() {
		return
	}
	// Raised in an `eval` or a `.` file inside the call, with a text
	// standing outside every call — the `-c` string, or an `eval` or `.`
	// at the top: the trap waits for that outer text to end, and goes on
	// waiting as the stop leaves the inner one, showing the parameters of
	// the call as deep as the inner text holds calls. See the axis and
	// Runner.errexitStopInsideTextInsideACall.
	if level, ok := r.errexitStopInsideTextInsideACall(); ok && !r.inSubshell {
		r.errexitTrapWaitsForTheEnd = true
		if level > 0 {
			params := r.paramsAtCallLevel(level)
			r.errexitTrapParams = &params
		}
		return
	}
	r.runExitTrapAndGoOnStoppingWith(ctx, r.runExitTrapWithTheCallsLocalsGone)
}

// errexitTrapWaitsForACommandToEnd reports whether the EXIT trap of a `set
// -e` stop waits for the stop to leave a simple command with redirections
// written on it — a call, an `eval`, a `.` — that the stop was raised
// inside. The statement that raised it has put its own list back by the
// time this is asked, so a list on a simple command still standing is one
// on a command the stop is leaving; the trap runs at the first statement
// the stop reaches once the innermost of those has ended, with whatever is
// left standing around it. See
// [Semantics.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals].
func (r *Runner) errexitTrapWaitsForACommandToEnd() bool {
	if r.errexitTrapWaitsFor == 0 {
		if r.simpleRedirListsStanding == 0 {
			return false
		}
		r.errexitTrapWaitsFor = r.simpleRedirListsStanding
		return true
	}
	return r.simpleRedirListsStanding >= r.errexitTrapWaitsFor
}

// errexitStopInsideTextInsideACall reports whether a `set -e` stop in a call
// was raised inside an `eval` text or a `.` file entered inside a call, with
// a text standing outside every call — the `-c` string, or an `eval` or `.`
// entered at the top — and how many calls the outermost such inner text has
// entered since: the level of the call whose parameters the stop's EXIT trap
// shows. Measured 2026-12-26 on bash 5.3.20, `trap 'echo "a=$1
// fn=${FUNCNAME[*]}"' EXIT; set -- top; set -e` and g ending in `false`:
//
//	                                     -c                script file
//	f() { eval 'g gg'; }; f arg          a=arg fn=         a=gg fn=g f main
//	the same, called `eval 'f arg'`      a=arg fn=         a=arg fn=
//	the same, called `. ./file`          a=arg fn=         a=arg fn=
//	h() { f arg; }; h hh                 a=hh fn=          a=gg fn=g f h main
//	g() { k kk; }, f() { eval 'g gg'; }  a=gg fn=          a=gg fn=g f main
//	f() { eval false; }; f arg           a=top fn=         a=arg fn=f main
//	eval 'g gg', no call outside it      a=gg fn=g         a=gg fn=g main
//
// So the outer text decides, and the level is the count of calls inside the
// inner one — not the call holding it: with h around f the trap reads h's
// `$1`, and with k under g it reads g's. FUNCNAME is empty and every local is
// gone, as at the outer text's end. A second text inside a call inside the
// inner one (`f() { eval 'g gg'; }`, `g() { eval 'k kk'; }`) reads `a=gg
// fn=g f` on both routes and is not modeled: it reads as the outer text
// rules here, `a=gg fn=` under `-c` and the view at the stop from a file
// (#7755).
func (r *Runner) errexitStopInsideTextInsideACall() (level int, ok bool) {
	outer := r.Route == RouteCommandString
	inCall := false
	for i, c := range r.evalContexts {
		switch c {
		case EvalContextFunctionBody:
			inCall = true
		case EvalContextEval, EvalContextSourcedFile:
			if !inCall {
				outer = true
				continue
			}
			if !outer {
				return 0, false
			}
			for _, c := range r.evalContexts[i+1:] {
				if c == EvalContextFunctionBody {
					level++
				}
			}
			return level, true
		}
	}
	return 0, false
}

// paramsAtCallLevel is a copy of the positional parameters of the call
// standing at level, counted from the first call at 1: the live list for the
// innermost, and otherwise the list the call above it saved. See
// Frame.outerParams.
func (r *Runner) paramsAtCallLevel(level int) []string {
	at := r.FunctionDepth()
	if level >= at {
		return slices.Clone(r.Params)
	}
	for i := len(r.frames) - 1; i >= 0; i-- {
		if !r.frames[i].IsFunction() {
			continue
		}
		if at == level+1 {
			return slices.Clone(r.frames[i].outerParams)
		}
		at--
	}
	return slices.Clone(r.Params)
}

// unsetParameterIsAnExitAtTheWord reports whether the stop being carried is a
// `${x?word}`, or a name `set -u` refused, that `set -e` makes an `exit 1` at
// the word, and leaves the status at 1 if so. Asked only where it could
// change something: a status other than 1, or a trap to place. See
// [Semantics.ErrexitMakesAnUnsetParameterAnExitAtTheWord].
func (r *Runner) unsetParameterIsAnExitAtTheWord() bool {
	if !r.errexit || r.Interactive || r.errexitStopped ||
		r.abandon != abandonParamError && (r.abandon != abandonError || !r.gaveUpOverAnUnsetParameter) {
		return false
	}
	if r.status == 1 && r.exitTrap == nil {
		return false
	}
	if !r.ask(r.sem().ErrexitMakesAnUnsetParameterAnExitAtTheWord,
		"`set -e` making `${x?word}` or a `set -u` refusal an `exit 1` at the word") {
		return false
	}
	r.status = 1
	return true
}

// runATopLevelErrexitTrapWhereExitWould runs the EXIT trap of a `set -e`
// stop with no call standing where `exit` would run it, under the
// redirections standing, in the dialect where a `set -e` stop has a view of
// its own. Asked only with a list standing, since with none the two places
// write to the same streams. See Runner.runExitTrapWhereTheExitWasWritten.
func (r *Runner) runATopLevelErrexitTrapWhereExitWould(ctx context.Context) {
	if !r.errexitStopped || r.errexitTrapWaitsForTheEnd || r.redirListsStanding == 0 || r.monitor {
		return
	}
	if !r.ask(r.sem().ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals,
		"the EXIT trap of a `set -e` stop in a call seeing its parameters without the calls' locals") {
		return
	}
	if r.errexitTrapWaitsForACommandToEnd() {
		return
	}
	if r.insideBorrowedText() && r.ask(r.sem().ExitTrapWaitsForBorrowedTextToBeLeft,
		"the EXIT trap waiting for the text an `exit` was borrowed into to be left") {
		return
	}
	r.runExitTrapAndGoOnStopping(ctx)
}

// runExitTrapWithTheCallsLocalsGone runs the EXIT trap of a `set -e` stop
// from inside the calls it is leaving, with every call's locals given back
// first and the redirections standing left as they are. The positional
// parameters and the call stack stay the innermost call's. The locals are
// not taken again afterwards: the stop goes on unwinding, and each call's
// return finds nothing left to put back. See
// [Semantics.ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals].
func (r *Runner) runExitTrapWithTheCallsLocalsGone(ctx context.Context) bool {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		sc := r.scopes[i]
		shadowed := sc.shadowedNames(nil)
		before := r.restoredActionValues(shadowed)
		for _, name := range shadowed {
			r.restoreShadowedName(sc, name)
		}
		r.speakRestoredAssignments(before, shadowed)
	}
	return r.runExitTrap(ctx)
}

// runExitTrapAndGoOnStoppingWith is runExitTrapAndGoOnStopping with the trap
// run by run, which reports whether the trap's own body exited.
func (r *Runner) runExitTrapAndGoOnStoppingWith(ctx context.Context, run func(context.Context) bool) {
	ctl, abandon, errexit := r.ctl, r.abandon, r.errexitStopped
	if !run(ctx) {
		r.ctl, r.abandon, r.errexitStopped = ctl, abandon, errexit
	}
}

// runExitTrapWithTheCallsStanding runs the EXIT trap from inside the calls a
// stop is leaving, in the view the dialect gives it there, and reports
// whether the trap's own body exited.
func (r *Runner) runExitTrapWithTheCallsStanding(ctx context.Context) bool {
	// With the script's own parameters back, in the dialects that show them
	// to it while the call's locals stay. See
	// Semantics.ExitTrapInsideACallSeesTheScriptsParameters.
	if r.ask(r.sem().ExitTrapInsideACallSeesTheScriptsParameters,
		"the EXIT trap inside an exiting call seeing the script's own parameters") {
		r.Params = r.scriptParamsUnderCalls
	}
	// And with the redirections standing at the `exit` undone first, in the
	// dialects that run the trap where the shell is left rather than where
	// the `exit` was written — the call stays, what was wrapped round it and
	// inside it does not. See Semantics.ExitTrapRunsWhereTheExitWasWritten.
	// Asked only with a list standing, since with none the two readings
	// write to the same streams.
	if r.redirListsStanding > 0 && !r.ask(r.sem().ExitTrapRunsWhereTheExitWasWritten,
		"the EXIT trap running where `exit` was written, under its redirections") {
		standing := r.shellUnderRedirsNow()
		r.setShellUnderRedirs(r.underRedirs)
		defer r.setShellUnderRedirs(standing)
	}
	// Runner.Finish reaches runExitTrap too, and finds nothing: the trap is
	// cleared on the way in, which is what keeps one body from running twice.
	return r.runExitTrap(ctx)
}

// insideAFunctionCall reports whether any frame standing is a call of a
// function, as against the script, a sourced file or a startup file.
func (r *Runner) insideAFunctionCall() bool {
	for _, f := range r.CallStack() {
		if f.IsFunction() {
			return true
		}
	}
	return false
}

// runExitTrapInsideTheExitingText fires `trap … EXIT` while the `eval` text
// or the sourced file a stop was raised in is still the place the shell is
// in, rather than leaving it to Runner.Finish once the shell has unwound to
// the top. Called by runSourcedText as the text stops, before any of what it
// set up — the text's name, its line numbering, a `.`'s operands — is put
// back. See [Semantics.ExitTrapRunsInsideTheExitingText] for the panel.
//
// At the end of the text and not at the `exit`, because the dialect that says
// yes leaves a function's frame first: a call standing below the stop is left
// whole, text it runs included, and the trap runs in the innermost text below
// it — so this is asked at each text the unwinding passes through, and the
// first one with no call standing under it is where the trap runs.
//
// Only for a stop the script asked for — `exit`, `set -e` firing, `${x?word}`
// in the dialect that makes it one, or a `return` with nothing left to return
// from. A signal's death, a canceled run and a fatal error are not measured
// here and keep the trap where it was.
func (r *Runner) runExitTrapInsideTheExitingText(ctx context.Context) {
	if r.exitTrap == nil || !r.stopLeavesTheShell() || r.insideAFunctionCall() {
		return
	}
	if !r.exitTrapMayRunBeforeTheEnd() {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsInsideTheExitingText,
		"the EXIT trap running inside the `eval` text or sourced file that stopped") {
		return
	}
	// A `set -e` stop inside a text read by a simple command with
	// redirections written on it waits for that command to end, where a
	// `set -e` stop has a view of its own. See
	// Runner.errexitTrapWaitsForACommandToEnd.
	if r.errexitStopped && r.simpleRedirListsStanding > 0 &&
		r.ask(r.sem().ErrexitStopShowsTheExitTrapTheCallsWithoutTheirLocals,
			"the EXIT trap of a `set -e` stop in a call seeing its parameters without the calls' locals") {
		return
	}
	// And in which of the texts standing: the innermost, which is the first
	// one asked, or the outermost, which the unwinding reaches last. The
	// `-c` string is a text of its own and the outermost wherever it is the
	// shell's, so under `-c` no `eval` or `.` is ever the outermost one. See
	// Semantics.ExitTrapRunsAsTheOutermostTextEnds.
	if !r.leavingTheOutermostText() && r.ask(r.sem().ExitTrapRunsAsTheOutermostTextEnds,
		"the EXIT trap running as the outermost text standing ends, rather than the innermost") {
		return
	}
	r.runExitTrapAndGoOnStopping(ctx)
}

// runExitTrapAsATrapActionEnds is runExitTrapInsideTheExitingText for a
// signal trap's action, which is a text of its own and the outermost one
// where it fired outside every other: `{ trap 'exit 0' USR1; kill -USR1 $$;
// } >o` runs bash's EXIT trap into `o` from a script file. Called by
// runTrapBody as the action ends, before what it set up is put back.
//
// Only for `exit`, since a `return` in an action with nothing to return from
// is refused and the action goes on; and only with a redirection standing,
// the one thing that tells this from the end of the shell, so the axes are
// never asked of a plain `trap 'exit' USR1`. Asked only of the dialect that
// runs the trap as the outermost text ends: the other one already ran it
// at the word, or inside a text the action read.
func (r *Runner) runExitTrapAsATrapActionEnds(ctx context.Context) {
	if r.exitTrap == nil || r.ctl != controlExit || !r.stopLeavesTheShell() || r.redirListsStanding == 0 ||
		r.insideAFunctionCall() || !r.leavingTheOutermostText() || !r.exitTrapMayRunBeforeTheEnd() {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsInsideTheExitingText,
		"the EXIT trap running inside the `eval` text or sourced file that stopped") {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsAsTheOutermostTextEnds,
		"the EXIT trap running as the outermost text standing ends, rather than the innermost") {
		return
	}
	r.runExitTrapAndGoOnStopping(ctx)
}

// leavingTheOutermostText reports whether the text runSourcedText is ending
// is the outermost one this shell is in: no `eval`, `.`, trap action or
// substitution body stands below it, and it is not inside the `-c` string.
// Read while that text still counts in Runner.indirection.
func (r *Runner) leavingTheOutermostText() bool {
	return r.indirection-1 == r.indirectionAtTheCopy && (r.Route != RouteCommandString || r.inSubshell)
}

// exitTrapMayRunBeforeTheEnd reports whether the EXIT trap may be run from
// somewhere other than the end of the shell at all, which the hooks that run
// it early each ask before their own axis.
func (r *Runner) exitTrapMayRunBeforeTheEnd() bool {
	// The ends Runner.Finish and Runner.Run run no EXIT trap at all: running
	// it here would run one they decline.
	if r.canceledChunk || r.trapInterrupt || r.heldExitSkipsTheExitTrap {
		return false
	}
	// And an `exit` in the EXIT trap's own body, which is already running
	// and would be entered again under itself.
	if r.inExitTrap {
		return false
	}
	// The rest keep the trap where it was because nothing has measured them
	// here: an interactive shell, a startup file, and a shell that hangs up
	// its jobs as it leaves, which orders the hangup against the trap at the
	// end of the shell — see Semantics.HangupAtExitPrecedesTheExitTrap. A
	// signal trap's body is not among them: measured 2026-10-30 on zsh 5.9.2,
	// `trap 'eval "exit 0"' USR1` and `trap '. ./inc.sh' USR1` fired from
	// line 6 locate the EXIT trap at `(eval):6` and `./inc.sh:2`.
	return !r.Interactive && r.startupDepth == 0 && (!r.hangUpJobsAtExit || !r.accountsForJobsAtExit())
}

// runExitTrapAndGoOnStopping runs the EXIT trap ahead of the end of the shell
// and then lets the stop go on unwinding exactly as it was, so the constructs
// it still passes through see the same stop: a try block's cleanup half reads
// whether this was `set -e`, and a `return` is still a `return` to the
// subshell it ends. A body that exited replaces it, as it would have at the
// end of the shell.
func (r *Runner) runExitTrapAndGoOnStopping(ctx context.Context) {
	r.runExitTrapAndGoOnStoppingWith(ctx, r.runExitTrap)
}

// runExitTrapWhereTheExitWasWritten fires `trap … EXIT` at the `exit` word,
// with every redirection standing there still in force, rather than once the
// shell has unwound and undone them. See
// [Semantics.ExitTrapRunsWhereTheExitWasWritten] for the panel.
//
// Called twice over: by `exit` itself, and by a function call as it is left.
// A function frame standing at the `exit` is the dialect's other axis —
// [Semantics.ExitTrapRunsInsideTheExitingCall] runs the trap inside it, and
// the dialect that says no leaves the frame first — so the `exit` asks only
// with no call standing, and each call asks again once its frame is popped,
// still under the redirections its caller wrote around it. The first place
// with no call standing is where the trap runs.
//
// Only for `exit`. `set -e` firing and `${x?word}` are stops of their own and
// are not measured here.
//
// And only with a redirection standing that the shell would put back. With
// none, the trap writes to the shell's own streams either way and the two
// readings cannot be told apart, so the axis must not be asked: an
// unanswered one is a refusal, and refusing `trap … EXIT; exit` would be a
// refusal of the ordinary shape.
func (r *Runner) runExitTrapWhereTheExitWasWritten(ctx context.Context) {
	if r.exitTrap == nil || r.ctl != controlExit || !r.exitRan || r.redirListsStanding == 0 ||
		r.insideAFunctionCall() {
		return
	}
	// And not under job control: the notices a finished job is owed and the
	// sentence about the jobs being left are written ahead of the trap at the
	// end of the shell, and nothing has measured that order here.
	if r.monitor || !r.exitTrapMayRunBeforeTheEnd() {
		return
	}
	if !r.ask(r.sem().ExitTrapRunsWhereTheExitWasWritten,
		"the EXIT trap running where `exit` was written, under its redirections") {
		return
	}
	if r.insideBorrowedText() && r.ask(r.sem().ExitTrapWaitsForBorrowedTextToBeLeft,
		"the EXIT trap waiting for the text an `exit` was borrowed into to be left") {
		return
	}
	r.runExitTrapAndGoOnStopping(ctx)
}

// insideBorrowedText reports whether this shell — this process, not the one
// it was copied from — is running text it was handed to read again: `eval`'s
// text, a sourced file, a trap's action, the body of the substitution it is,
// or the `-c` command string itself.
func (r *Runner) insideBorrowedText() bool {
	if r.indirection > r.indirectionAtTheCopy {
		return true
	}
	return r.Route == RouteCommandString && !r.inSubshell
}

// stopLeavesTheShell reports whether the stop being carried is one the script
// raised and nothing between here and the top will catch: an `exit`, `set -e`
// firing or a `${x?word}`, or a `return` with no function and no sourced file
// left to return from.
func (r *Runner) stopLeavesTheShell() bool {
	switch r.ctl {
	case controlExit:
		return r.exitRan || r.errexitStopped || r.abandon == abandonParamError
	case controlReturn:
		return r.sourceDepth == 0
	}
	return false
}
