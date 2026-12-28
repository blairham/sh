// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"slices"
	"strings"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// control is how break, continue and return leave a construct without
// unwinding the whole interpreter. They are not errors: a `break` that reaches
// the top is a misuse, but a `break` inside a loop is ordinary control flow,
// and modeling it as an error would make every caller check for something
// that is not a failure.
type control uint8

const (
	controlNone control = iota
	controlBreak
	controlContinue
	controlReturn
	// controlExit is a fatal error: the shell abandons the script. Nothing
	// consumes it — not loopControl, not the function-call site — so it
	// unwinds past every construct to Run, which is exactly what "fatal"
	// means and what break, continue and return each deliberately are not.
	controlExit
	// controlAbandon gives up the statement being run and goes on to the
	// next one. It unwinds like controlExit — past loops, functions, groups
	// and subshells alike — and is consumed at the top-level statement loop
	// rather than at Run, which is the whole of the difference.
	//
	// Measured, and it is a third thing rather than a shade of the other
	// two. bash refuses an assignment to a readonly name, reports it, and
	// abandons what it was running:
	//
	//	readonly r=1
	//	for i in 1 2; do r=2; echo one; done     the loop stops, `one` never prints
	//	echo two                                 and this runs
	//
	// The same in a function body, an `if`, a group and a subshell: every
	// shape gives up at the top-level statement boundary and the shell
	// carries on at the next one. Neither fatal nor survivable, which is
	// why neither of the existing two could express it.
	controlAbandon
)

// condList runs a list whose status is being *tested* rather than required to
// succeed, so `set -e` does not fire inside it.
//
// The suppression is a counter on the runner, so it reaches whatever the
// condition calls: a function invoked from an `if` has it suppressed all the
// way down. That is measured and unanimous, and it is the part of `set -e`
// most implementations get wrong.
func (r *Runner) condList(ctx context.Context, list []*syntax.Stmt) error {
	r.tested++
	defer func() { r.tested-- }()
	return r.runList(ctx, list)
}

// runList executes a list of statements, stopping early if one of them
// transferred control.
func (r *Runner) runList(ctx context.Context, list []*syntax.Stmt) error {
	if len(list) == 0 {
		// A body written as nothing succeeds rather than leaving the status
		// the command before it set. Only two dialects can write one — `{ }`
		// and `( ; )` are parse errors in the other four — and both measure
		// the same, 2026-09-12 with `env -i PATH=/usr/bin:/bin` and a scratch
		// HOME:
		//
		//	false; { }; echo $?                 0   zsh
		//	false; { ; }; echo $?               0   ksh93 and zsh
		//	false; ( ; ); echo $?               0   ksh93 and zsh
		//	false; for i in a; do ; done; echo $?
		//	                                    0   ksh93 and zsh
		//
		// Here rather than at each construct, because every one of them
		// reaches this and the answer is the same for all of them. The
		// constructs that set 0 for a body they never *entered* — a `case`
		// with no matching arm, an `if` with no `else`, a loop with no
		// iterations — already do so on their own paths and are unaffected;
		// those agree in all six columns and always did.
		r.status = 0
	}
	for _, st := range list {
		if err := r.stmt(ctx, st); err != nil {
			return err
		}
		if r.ctl != controlNone {
			return nil
		}
	}
	// The end of a list is a command boundary too, and it is the last one a
	// subshell has: a handler runs *between* commands, so an element whose
	// final write broke its own pipe would set a handler for exactly that and
	// never reach one. See runSelfRaisedTraps for what the panel does.
	//
	// Here rather than where the subshell's body is started, which is the
	// difference between running the handler inside the element's
	// redirections and running it after they have been taken down. Measured
	// with the element's standard error sent to a file: dash, bash 5.3, ksh93
	// and zsh all put the handler's output in that file.
	r.runSelfRaisedTraps(ctx)
	return nil
}

func (r *Runner) group(ctx context.Context, c *syntax.Group) error {
	// A brace group runs in *this* shell, so its assignments escape. That is
	// the whole difference between it and a subshell.
	if r.openTrace != nil {
		// See Runner.handedTextWrittenBeforeACopy.
		defer r.handedTextWrittenBeforeACopy()()
	}
	tail := r.isTail(c)
	if tail {
		// Run straight through, so its last command is the shell's last. See
		// unforkedtail.go.
		r.handTail(c.List)
	}
	r.groupsRedirs = true
	return r.withRedirs(ctx, c.Redirs, func() error {
		err := r.runList(ctx, c.List)
		if tail && err == nil {
			// Under the group's own redirections. See exittrapinthetail.go.
			r.runExitTrapInsideTheLastCommand(ctx, c.Pos())
		}
		return err
	})
}

func (r *Runner) subshell(ctx context.Context, c *syntax.Subshell) error {
	// A subshell gets a copy of the state, so nothing it does escapes. This
	// is a copy rather than a forked process, which is honest for everything
	// the corpus asks and would not be for a background job or a trap; those
	// are not here yet.
	//
	// The copy is taken *inside* the body, so the parentheses' own
	// redirections are opened out here — which is where they have to be
	// opened, since a real shell opens them in the child it has already
	// forked and there is no child here to open them in. What that costs is
	// the word the redirection is aimed at: this shell expanded it, so a
	// write in it escaped and a failure in it was this shell's, and `(
	// echo RAN ) > $(( 1/0 ))` ended the script where three of the five
	// columns carry on. Naming the owner is how the parentheses get an
	// answer of their own without a fork — see redirOwnerASubshell and
	// Semantics.RedirectTargetOnASubshellExpandsInTheSubshell (#4695).
	return r.withRedirsOwnedBy(ctx, c.Redirs, redirOwnerASubshell, func() error {
		sub := r.clone()
		sub.storeGiveUpReader = storeGiveUpReaderSettles
		// And whether they are a subshell run in place or the process they
		// are the last command of. See subshellcount.go.
		runInPlace := !r.parenthesesAreTheProcess(c)
		if !runInPlace {
			sub.countAsTheSameShell(r)
		}
		// And what the dialect that does not fork them holds while they run.
		r.enterParentheses(sub, c)
		// Given back once the body, its EXIT trap and everything below have
		// finished with the clone's tables. See sharedtable.go.
		defer sub.releaseSharedTables()
		// How far a `break` inside the parentheses can reach is the
		// subshell's question, asked at the `break` — see
		// Runner.loopControlFloor. Recorded here and not in clone() because
		// this is the boundary the panel splits over: a command substitution
		// and a pipeline element are subshells too and neither is one.
		sub.subshellLoopFloor = sub.loopDepth
		// And what the copy is, for the notice a child it starts dies with.
		// See Runner.recordKilled.
		sub.parensFork, sub.parensTail = c, forkExecTailOf(c.List)
		// And where the parentheses close, which is where this dialect
		// reports a refusal raised by a definition inside them — measured, and
		// not the line of the statement the parentheses sit in. Recorded here
		// for the reason above: a command substitution and a pipeline element
		// are copies too and neither is a `( )`. See Runner.subshellLine.
		sub.subshellLine = r.lineOf(c.End())
		// Which is also where the copy's killed notices are located, in
		// the dialect that keeps a mark for them. See noticeline.go.
		r.markAForksOwnLine(sub, c)
		// And the arrays it inherited are a *view* rather than a fork's copy,
		// which one column's element unset is about — the same reading a
		// `$( … )` gets and a background job, a pipeline element and a
		// process substitution do not. See Runner.unsetEmptiesAnUnwrittenArray.
		sub.arraysAreAView = !r.forkedForABackgroundJob
		// And whether these parentheses are a subshell the dialect that
		// asks runs in its own process rather than a fork: not where they
		// are a background job's body or a pipeline element that is not the
		// last. See Runner.subshellUnforked.
		sub.subshellUnforked = !r.forkedForABackgroundJob && !r.midPipeline
		// And whether `set -e` stands live around them, for what a death
		// their `kill` sends the shell shows. See
		// Runner.copysSelfAimedDeathShows.
		if !r.inSubshell {
			sub.copyUnderErrexit = sub.subshellUnforked && r.errexit && r.tested == 0
		}
		// And one a fatal signal from outside waits for, in the dialect
		// that runs them in its own process. See unforkeddeath.go.
		if sub.subshellUnforked {
			defer r.enterAnUnforkedSubshell(sub)()
			// And they lose a handler a substitution's signal left held,
			// in the dialect that loses it to a subshell. See
			// Runner.loseAHeldHandlerToASubshell.
			r.loseAHeldHandlerToASubshell()
			// And what arrived since a first child the subshell they are in
			// started. See subshellchild.go.
			r.aSubshellStarts()
		}
		// And a background body's death, in the same dialect, wherever the
		// body runs them. See exittrapinabody.go.
		r.holdTheBodysDeathIn(sub)
		// And a signal aimed at the job, where these parentheses are the
		// job's fork: their traps are the ones it reaches. See
		// bodyinbox.go.
		if r.inboxGoesToTheParentheses {
			sub.inbox, sub.inboxGoesToTheParentheses = r.inbox, false
			// And the ignores the job holds as its own trap entries are
			// still its own in here, not ignores these parentheses
			// inherited: they are the same process. See
			// Semantics.BackgroundJobListsItsInterruptIgnores.
			if r.ownsItsInterruptIgnores {
				for _, name := range []string{"INT", "QUIT"} {
					if action, ok := r.traps[name]; ok && action == "" {
						delete(sub.inheritedIgnored, name)
					}
				}
			}
		}
		sub.inheritJobs(jobBoundaryCompound)
		if r.runsUnforked(c) && !sub.jobsInherited {
			// Unless nothing follows them, which leaves them unforked in
			// that dialect and its markers moving. See unforkedtail.go.
			sub.runAsTheShellItself(c, r)
		} else {
			// And the parentheses are a job of their own in one dialect, so
			// the jobs this body starts are numbered from two and never take
			// the `+`. See Runner.runAsItsOwnJob.
			sub.runAsItsOwnJob(r)
			if r.subshellBecomesTheTail(c) {
				// The parentheses are the last thing the shell runs, so
				// their own last program is the one it becomes. See
				// subshellBecomesTheTail.
				sub.tailSubshell = true
				sub.handTail(c.List)
			} else if r.tailPutsNothingBack(c) {
				// Run through to the shell's end, as far as putting streams
				// back goes. See tailPutsNothingBack.
				defer sub.handTailToPutNothingBack(tailCommandOf(c.List), tailPipelineOf(c.List))()
			}
		}
		// The group a real shell's fork would have given these parentheses,
		// for a body that asks which process it is. Its lifetime is the
		// body's own run: the caller joins here before carrying on, so there
		// is nothing left of the subshell to hold it open. See
		// Runner.anchorForkedBody.
		defer sub.anchorForkedBody()()
		// And a job of its own where a real shell forks the parentheses at
		// all, which is everywhere but the dialect that runs them in its own
		// process. Read rather than asked: what it decides is only consulted
		// by a group kill under the monitor. See jobgroupsignal.go.
		if !sub.subshellUnforked || r.sem().SubshellRunsOnAfterSignalingTheShell != No {
			sub.process.job = aJob
			if r.elementIsTheParentheses {
				// Unless these parentheses are a pipeline element's whole
				// command, which are the element's fork and in the
				// pipeline's group as it is: a later element leads none.
				// Measured 2026-12-01 on bash 5.3.20, `set -m; : | (
				// p=$BASHPID; kill -0 -- -$p )` is `No such process`, as
				// the braces are (#7332).
				sub.process.job, sub.process.isTheElement = r.process.job, true
			}
		}
		sub.elementIsTheParentheses = false
		sub.inParensBody = true
		// An interrupt from outside waits for the whole body, as for the
		// child it stands for. See Runner.holdInterruptsForParentheses.
		endTheHold := r.holdInterruptsForParentheses()
		err := sub.runList(ctx, c.List)
		// Only the last arrival since their first child outlives them. See
		// subshellchild.go.
		sub.loseArrivalsSinceTheFirstChild(true)
		endTheHold(sub.diedOfSig == syscall.SIGINT)
		if sub.tailReached {
			// The program the parentheses came to is the shell's. See
			// Runner.TailReached.
			r.tailReached = true
		}
		heldAnInterrupt := false
		if sub.interruptAtParenthesesEnd() && !sub.holdsAnInterruptAtItsEnd() {
			// An interrupt left pending inside the parentheses ends the
			// shell as they end. See interruptAtParenthesesEnd. Unless they
			// wait a death out, where it is the death they hold, handed on
			// below. See unforkeddeath.go.
			sub.signalDeath("INT", syscall.SIGINT)
			sub.heldInterruptDeath = true
		} else if sub.unforked != nil && sub.signals != nil && sub.signals.outside.name == "INT" {
			heldAnInterrupt = true
		}
		// What its `alias` *named* outlives it in one column, where the
		// values it defined do not. Taken here, with the body finished, so
		// nothing is shared while both are running. See
		// Runner.adoptAliasNames.
		r.adoptAliasNames(sub)
		r.adoptTheEmptyLocals(ctx, sub)
		// And what its traps had the process catching. See adoptTheCatches.
		r.adoptTheCatches(sub)
		// And the command hash, in the dialect whose parentheses share it.
		r.adoptCommandHash(sub)
		// The subshell is over, which for a real shell is a process exit: its
		// own EXIT trap runs here, before the status is read, so a handler
		// that exits with one of its own is the status these parentheses
		// report. See Runner.endSubshell.
		//
		// A give-up ending them over a refused store in an expansion settles
		// first, so the trap reads what the parentheses report.
		if sub.ctl == controlAbandon || sub.ctl == controlExit {
			sub.settleAnExpansionStoreGiveUp(true)
		}
		sub.endSubshell(ctx)
		if runInPlace {
			r.leaveASubshellRunInPlace()
		}
		// The status and what produced it travel together: a subshell whose
		// last command a signal killed is a signal death out here too, and
		// a pipeline substituting the status has to know that.
		r.status, r.diedOfSig = sub.status, sub.diedOfSig
		// And a program the parentheses ran as a child of a job's and
		// reported is not their death either: measured, `( { K; } ) & wait
		// $!` writes K's notice alone in bash 5.3.20, at 158. See
		// jobbodykilled.go (#7653).
		if sub.killedNoticed && sub.killedBySig == 0 {
			r.killedNoticed = true
		}
		// A status of 256 + N ending parentheses that are the last thing the
		// shell runs is read as their own death by N, in the dialect that
		// reads it so. See dieOfTheExitStatus.
		if r.tailParensEndOnTheirSignal(c, sub.status) {
			r.subshellDeathStatus = sub.status
		}
		// And parentheses that are the last thing the shell runs, inside a
		// `function name { … }` call's own table, are where it ends. See
		// keywordcalltail.go.
		r.endTheShellAtATailCopy(r.isTail(c))
		if heldAnInterrupt && r.runningAPipelinesLastElement {
			// Parentheses ending a pipeline end as killed by the interrupt
			// they held, where lone ones leave their own status. See
			// unforkeddeath.go.
			r.status = r.signalDeathStatus(syscall.SIGINT)
		}
		if sub.heldInterruptDeath {
			// And the shell around them with it, all the way out.
			r.signalDeath("INT", syscall.SIGINT)
			r.heldInterruptDeath = true
		}
		// And a fatal signal from outside the body held is this shell's now.
		// See unforkeddeath.go.
		r.takeOverAHeldDeath(sub)
		// And a trapped signal the body sent the shell ends the subshell
		// around it too. See subshelltrappedsignal.go.
		r.takeOverAnEndWhereASignalLanded(sub)
		// And a signal that ended the *parentheses themselves* is a child
		// this shell has to say something about, in the dialect that says
		// anything about one. It is the same sentence an external command
		// killed by a signal gets and the same questions decide it — see
		// Runner.reportKilled, which is where `ReportsACommandKilledBySignal`
		// and its three neighbors are asked — because a real shell's `( … )`
		// *is* a child and there is nothing about this shape for a dialect to
		// answer twice (#4649).
		//
		// `diedOfItsOwnSignal` and not `diedOfSig`, and the pair is the whole
		// of the distinction: a signal that ended something the body *ran* is
		// already reported in there and carried out here in the status, so
		// reporting on `diedOfSig` would write `( /bin/sh -c … )` twice for
		// the one death. Only a body that signaled itself — which is
		// `$BASHPID` and `$sysparams[pid]`, the two ways a script can name it
		// (see selfkillbody.go) — reaches this.
		//
		// Not a body killed as a background job, which is a job that ended
		// and is reported as one, when the shell next reports its jobs — not
		// a sentence the parentheses write the moment they die. See
		// bodyinbox.go.
		//
		// Nor parentheses that *are* a background job, however the signal
		// reached them — their own `kill $BASHPID`, a copy's, one taken in
		// `wait`. `( … ) &` forks once and the parentheses are that fork, so
		// their death is the job's and the job's notice is the one sentence
		// it gets: measured 2026-11-04 on bash 5.3.20, `( kill -USR1
		// $BASHPID; echo after ) & wait $!` writes one notice naming the
		// parentheses and `kill -TERM` writes none (#7387). See
		// theForkIsTheParentheses.
		//
		// Nor one the shell is dying of as well. A signal the body sent the
		// group it shares with the shell killed both at once, and a shell
		// that is dead says nothing about its child. See
		// signalTheGroupFromASubshell.
		//
		// And nor one that this body is dying of. The same signal reached
		// every body around the sender, which is a member of the group too,
		// and a real one died of it while it waited — so what it left is
		// settled here, before anything else of this body's runs, rather
		// than at its next command.
		dying := r.settleCopiesSignals()
		if !dying && r.elementCmd == syntax.Command(c) && sub.diedOfItsOwnSignal() && !sub.diedAsAJob {
			// Parentheses that are a pipeline element are the element's own
			// process, so a signal they died of is the element's death, and
			// the shell reports the element as the pipeline's — which it
			// already did without the monitor, where the group kill reached
			// the element too. Under the monitor the element is a job of its
			// own and nothing else carried the death across. Measured
			// 2026-12-02 on bash 5.3.20, `set -m; trap 'echo T' USR1; : |
			// (kill -USR1 0; echo in)` writes the pipeline bare, where this
			// wrote the located notice for the parentheses (#7527).
			if name, ok := signalName(sub.diedOfSig); ok {
				r.signalDeath(name, sub.diedOfSig)
				dying = true
			}
		}
		theJob := r.inboxGoesToTheParentheses
		if sub.diedOfItsOwnSignal() && !sub.diedAsAJob && !theJob && !r.dyingOfASubshellsSignal() && !dying {
			// The group the body leads is its process id as far as anything
			// that asked is concerned, and asking is how the script got the
			// number it signaled — so it is already started and this starts
			// nothing. See Runner.anchoredGroup.
			pid, asked := sub.anchoredGroup()
			if !asked {
				// Except a body that signaled the group it shares with the
				// shell, which reaches it without its number. The number the
				// notice carries is its own all the same, so it is started
				// now, once, for the one sentence that prints it.
				pid, _ = sub.SubshellProcessGroup()
			}
			r.reportKilled(sub.diedOfSig, pid)
		}
		// A fork this shell just waited for, which is where a coprocess that
		// ended is noticed. See Runner.retireCoproc for the measurements.
		r.retireCoproc()
		// And it is a child reaped, which is the other thing that happens
		// here in a shell that forks: one for the parentheses, whatever ran
		// inside them. See Runner.childReaped.
		r.childWaitedFor()
		r.noticeFinishedJobs()
		// And a job a signal has already ended is one this reap saw, where
		// the parentheses are a fork. See
		// Semantics.WaitIsQuietForADeathASubshellsReapSaw.
		r.markSignalDeathsSeenByAForegroundReap(reapOfASubshell)
		// What the copy aimed at this shell and left waiting, for the
		// constructs around it to answer where the dialect answers it. See
		// answerACopyBeforeItsRedirectionsGo.
		r.noteACopysArrival(c)
		return err
	})
}

func (r *Runner) ifClause(ctx context.Context, c *syntax.IfClause) error {
	return r.withRedirs(ctx, c.Redirs, func() error {
		// The condition is a *list* judged by its last command, which is why
		// this runs the whole thing and then looks at the status.
		//
		// A condition that gave up rather than answering is checked for after
		// each one, the same way `loop` does and for the same reason: there
		// is no answer to read, and the status it left is the construct's.
		// Without it the `if` reported success for having taken no branch —
		// `if (( 1+ )); then :; fi` in the dialect that abandons over a math
		// error ended the script at 0 where ksh93 ends it at 1, so the shell
		// stopped and then said it had succeeded.
		// What the field draws for each part — see openruntime.go.
		defer r.openRuntime("if").undo()
		// Whichever branch runs is the shell's last, where the `if` is. See
		// unforkedtail.go.
		tail := r.isTail(c)
		branch := func(list []*syntax.Stmt) error {
			if !tail {
				return r.runList(ctx, list)
			}
			r.handTail(list)
			err := r.runList(ctx, list)
			if err == nil {
				// See exittrapinthetail.go.
				r.runExitTrapInsideTheLastCommand(ctx, c.Pos())
			}
			return err
		}
		if err := r.condList(ctx, c.Cond); err != nil {
			return err
		}
		if r.ctl != controlNone {
			return nil
		}
		if r.status == 0 {
			r.replaceOpenRuntime("then")
			return branch(c.Then)
		}
		for _, e := range c.Elifs {
			r.replaceOpenRuntime("elif")
			if err := r.condList(ctx, e.Cond); err != nil {
				return err
			}
			if r.ctl != controlNone {
				return nil
			}
			if r.status == 0 {
				r.replaceOpenRuntime("elif-then")
				return branch(e.Then)
			}
		}
		if c.HasElse {
			r.replaceOpenRuntime("else")
			return branch(c.Else)
		}
		// No branch ran, so the `if` itself succeeded.
		r.status = 0
		return nil
	})
}

func (r *Runner) loop(ctx context.Context, c *syntax.LoopClause) error {
	return r.withRedirs(ctx, c.Redirs, func() error {
		// What the loop will report, kept rather than read off the runner at
		// the end: the condition runs once more after the final iteration
		// and overwrites the live status with its own.
		//
		// Zero means a loop whose body never ran, which exits 0 whatever
		// preceded it, and after that it is the body's last status. Both
		// halves are one rule and neither can be dropped: `while [ $i -lt
		// 1 ]; do i=1; true; done` is 0 even though the condition that
		// ended it was *false*, so it is the body being reported and not
		// the condition, and `false; while false; do :; done` is 0 rather
		// than 1. Unanimous across the panel, and POSIX says the same.
		//
		// It is a local and not `r.status = 0` up here, because the live
		// status belongs to the last command that ran until this loop has
		// something of its own to say: the condition can *see* it —
		// `false; while [ $? -eq 0 ]; do …` does not run in any shell in
		// the panel, and resetting first made it run in ours.
		defer r.enteringLoop()()
		// A loop with nothing to test *and* nothing to run never stops, in
		// either keyword. One grammar admits the shape at all — `until; do
		// done` is refused by bash 5.3, ksh93, dash and BusyBox ash, as is an
		// incomplete `until` at end of input — so zsh 5.9.2 is the whole of
		// the expectation. Measured 2026-09-20, `timeout 3 env -i
		// PATH=/usr/bin:/bin LC_ALL=C zsh -f s.sh`, standard input on the
		// null device:
		//
		//	until; do \n done; echo C     never returns, 99% CPU
		//	while; do \n done; echo C     never returns
		//	echo A; until                 never returns
		//	echo A; while                 never returns
		//
		// and the two rows that say it takes *both* lists rather than either
		// one:
		//
		//	until; do :; done; echo C     `C`, status 0
		//	echo A; until true            `A`, status 0
		//
		// An empty condition on its own is status 0 — which is what stops the
		// first of those and what makes `while; do :; done` run forever — and
		// an empty body on its own changes nothing. Read as "an empty
		// condition is 0" alone, which is what this shell did, `until` leaves
		// before its first pass and exits 0 where zsh is still going; the
		// reading looks right for exactly as long as nobody runs the `while`
		// row beside it, and `while` and `until` sat in one row of this
		// issue's table for four passes (#3852).
		bare := len(c.Cond) == 0 && len(c.Body) == 0
		body := 0
		for {
			// The one loop the cancel door in `command` cannot see, because
			// it runs no command to pass through it — see cancel.go, which
			// puts the check there on the reasoning that a loop of the
			// shell's own commands has nowhere else to be noticed. A loop
			// with no commands in it at all is the gap that leaves, and it
			// was reachable before this as `while; do \n done`.
			if r.canceled() {
				return nil
			}
			if err := r.condList(ctx, c.Cond); err != nil {
				return err
			}
			if r.ctl != controlNone {
				// The condition gave up rather than answering — an
				// interrupt at the prompt, a refused assignment — so there
				// is no answer to read and the status it left is the loop's.
				// Reading it as a condition instead put the loop's own
				// bookkeeping over the top of it, so `while :; do …; done`
				// interrupted reported 0 where the same interrupt in a `for`
				// reported 130.
				return nil
			}
			if !bare {
				done := r.status == 0
				if c.Until {
					done = !done
				}
				if !done {
					r.status = body
					return nil
				}
			}
			if err := r.runList(ctx, c.Body); err != nil {
				return err
			}
			body = r.status
			if stop := r.loopControl(); stop {
				return nil
			}
			// A whole pass, and the loop is about to take another. A
			// background job standing here has run a round on nothing the
			// shell can watch, so its pid is as settled as it will get —
			// see settleBackgroundJobAtALoopsBackEdge (#1283).
			r.settleBackgroundJobAtALoopsBackEdge()
		}
	})
}

func (r *Runner) forClause(ctx context.Context, c *syntax.ForClause) error {
	// And a `for` moves the reader to its own first line for as long as it
	// runs, which is what a `select` nested in one reports — see
	// Runner.readersLine and Diagnostics.SelectNameIsLocatedAtTheReader. The
	// clause's own refusal below is unaffected: that one is located at the
	// clause, which is this same line.
	outerReader := r.readersLine
	r.readersLine = r.lineOf(c.Pos())
	defer func() { r.readersLine = outerReader }()
	// And it moves the register a function definition's refusals read, which
	// is a second field with its own setters — see Runner.constructLine.
	defer r.enterLineConstruct(c.Pos())()
	return r.withRedirs(ctx, c.Redirs, func() error {
		if c.RefusedName != "" {
			// The word standing where the variable belonged is not a name,
			// and this dialect carried it here rather than refusing the
			// parse — see ForNameRunForm.
			//
			// **Inside the redirections and not before them**, which was
			// measured because the first guess was wrong: the loop never
			// runs, so it looked as though its `>f` should not be opened
			// either. It is. `for 1x in a b; do :; done > madefile` leaves
			// `madefile` behind in bash 5.3, bash 3.2, bash-as-`sh` and
			// ksh93 alike — all four report the name, all four create the
			// file — so the redirection belongs to the *clause* and is made
			// before anything about the variable is asked.
			r.refuseForName(c.RefusedName, len(c.Redirs) > 0, false)
			return nil
		}
		// An absent word list iterates the positional parameters; an empty
		// one iterates nothing. HasItems is what tells them apart, and a nil
		// slice could not.
		var items []string
		r.beginHeading()
		if c.HasItems {
			endGlobUnit := r.beginGlobUnit()
			// One list for a refused pattern too, raised once every word
			// is expanded. See Runner.holdPathnameRefusal (#6677).
			closeList := r.openWordList()
			failedBefore := r.expansionHasFailed()
			// And one list for the pathname stage, which runs once every
			// word is expanded. See interp/pathnamestage.go (#6768).
			var waiting []heldGlob
			for _, w := range c.Items {
				if r.expansionFailedHere(failedBefore) {
					break
				}
				items, waiting = holdGlob(items, waiting, r.expandWordEscaped(w), false, false)
			}
			items = r.pathnameStage(items, waiting, nil)
			r.raiseHeldRefusal()
			closeList()
			endGlobUnit()
			// The list is behind us. See headerhandler.go.
			r.holdAHeaderHandlerForACommand()
		} else {
			// The list a loop over the parameters walks is fixed when the
			// loop starts, which matters in the one dialect whose loop
			// variable may be a positional parameter's *number*: `set -- p
			// q r; for 1; do` writes `$1` on every pass and still reads
			// `p`, `q`, `r`, leaving `r q r` behind. Measured 2026-09-15 on
			// zsh 5.9.2.
			//
			// No copy is taken here, and that is asserted rather than
			// assumed: every store that writes a parameter replaces the
			// slice rather than writing through it — see paramsExtendedTo,
			// which builds a new one — so this keeps the list it was given.
			// A copy added as a belt survived its own mutant, which is the
			// evidence that it decided nothing.
			items = r.Params
		}
		if r.failedHeading() {
			// The word list is what the loop iterates, so a failure in it
			// costs the loop rather than one pass of it: the body must not
			// run over a word the shell has just said it could not read.
			// It ran three times for `for i in a "$((1/0))" b` (#1215).
			return nil
		}
		for _, name := range c.Names {
			// A dotted variable whose parent is missing, refused once the
			// words are expanded and before any pass. See
			// Runner.refuseALoopNameWithNoParent (#6794).
			if r.refuseALoopNameWithNoParent(name) {
				return nil
			}
		}

		// The same two questions the conditional loops answer, and the same
		// local for the same reason: what the loop reports is 0 until its
		// body has run and the body's last status afterwards, while `$?`
		// inside the body is still the last command's until the body sets
		// one. `false; for i in a b; do echo $?; done` prints 1 and then 0
		// in every shell in the panel — the first iteration sees what
		// preceded the loop — and a reset written up here printed 0 twice.
		defer r.enteringLoop()()
		body := 0
		// The name count is the stride: a loop with two names takes two words
		// on every pass, which is zsh's `for key value ( a 1 b 2 )`. One name
		// is every other shell and every other loop, and the arithmetic is
		// the same for it.
		//
		// Guarded rather than assumed, because a Runner can be handed a tree
		// nobody parsed and a stride of zero is an endless loop rather than a
		// wrong answer.
		stride := len(c.Names)
		if stride == 0 {
			return nil
		}
		for i := 0; i < len(items); i += stride {
			// The head again, for the readings that write one per pass. A
			// loop over no items writes none, which is what an empty list
			// measures to in both of them: the head is the pass and not the
			// construct.
			// Or, where the head names the pass's own value, once the names
			// are assigned, below. See Semantics.DebugTrapHeadFiresOnItsExpansion.
			named := r.headFiresOnItsExpansion()
			if !named {
				r.debugPass(ctx, c)
			}
			// The two answers part here. An action that unwound ends the
			// loop, and one that merely refused this head costs this pass
			// and no more — measured on bash 5.3.15, 2026-09-14, an action
			// refusing the second pass's head of `for i in 1 2 3; do echo
			// b$i; done` writes `b1` and `b3`. Read before the unwind test
			// so the flag is taken away on both routes.
			skipped := r.debugTrapSkipped()
			if r.ctl != controlNone {
				return nil
			}
			if skipped {
				continue
			}
			// A final pass with fewer words than names leaves the names it
			// did not reach **empty rather than unset** — measured 2026-09-06
			// in zsh 5.9.2, `for a b ( 1 2 3 ) { … }` reads `[3][]` on its
			// second pass and `${b-U}` is `[]` there, not `U`. The body still
			// runs for that pass; an empty list runs it no times at all.
			for j, name := range c.Names {
				it := ""
				if i+j < len(items) {
					it = items[i+j]
				}
				if !r.forNameAssigned(name, it) {
					return nil
				}
			}
			if named {
				r.debugPass(ctx, c, items[i:min(i+stride, len(items))]...)
				skipped := r.debugTrapSkipped()
				if r.ctl != controlNone {
					return nil
				}
				if skipped {
					continue
				}
			}
			// After the assignments, because zsh traces the assignments
			// themselves — one line per name, measured `a=1` then `b=2` then
			// the body — and before the body, because bash's header is the
			// line that introduces the iteration.
			r.traceForNames(c.Header, c.Names, items, i)
			lastPass := i+stride >= len(items) && r.isTail(c)
			if lastPass {
				// The last pass is the shell's last; the ones before it are
				// not. See unforkedtail.go.
				r.handTail(c.Body)
				r.tailInALoop = true
			}
			if err := r.runList(ctx, c.Body); err != nil {
				return err
			}
			if lastPass {
				// See exittrapinthetail.go.
				r.runExitTrapInsideTheLastCommand(ctx, c.Pos())
			}
			body = r.status
			if stop := r.loopControl(); stop {
				return nil
			}
		}
		r.status = body
		return nil
	})
}

// forNameAssigned writes one of a `for` loop's names for a pass. False is the
// loop giving up before its body.
func (r *Runner) forNameAssigned(name, it string) bool {
	if r.selfNameref(name) {
		// A reference aimed at its **own name** is written
		// *through* rather than re-pointed, which is the one
		// shape the rule below does not reach: there is no other
		// name for it to be re-aimed at, and an assignment to it
		// resolves outward to the cell the binding stands in
		// front of. So the loop variable takes the same road
		// `ref=X` takes, warning and all.
		//
		// Measured 2026-09-24 on bash 5.3.20 and bash 5.3.15
		// alike, from script files, with an outer `ref=B`:
		//
		//	f() { typeset -n ref=ref
		//	      for ref in X Y; do printf '<%s>' "$ref"; done; }
		//	  `<X><Y>`, the outer `ref` left holding `Y`, and per
		//	  iteration the write's `maximum nameref depth (8)
		//	  exceeded` then the read's `circular name reference`
		//
		// Here the loop re-pointed it, so `$ref` read empty on
		// every pass and the caller's value never changed — a
		// write that went nowhere at status 0.
		//
		// **A word that is no name is a value here, not a
		// refusal**, which is the other half of not being a
		// re-aim: `for ref in /` writes `/` through at 0 and runs
		// the body, where the same word over an *aimed* reference
		// ends the loop. So this branch stands ahead of that
		// check rather than behind it.
		//
		// False is nowhere outside the reference to land: the loop
		// gives up and the body does not run. See
		// selfNamerefStored, where the row is.
		return r.selfNamerefStored(name, it)
	}
	if r.outputParameterIsACycle(name) {
		// A reference into the shell's own cycle is not
		// re-pointed: the store is refused as a freeze refuses
		// it, and the loop gives up before its body. Measured,
		// `for a in c; do echo body; done` over `declare -n a=b
		// b=a` is one warning and 1 in bash 5.3.20, with `a`
		// still aimed at `b`. See Runner.outputParameterIsACycle.
		return r.setLoopNameOrStop(name, it)
	}
	if r.chainReachesASelfReference(name) {
		// A reference whose chain reaches a self reference is written
		// through and not re-aimed: the depth warning, and the body runs
		// with the reference still aimed where it was (#8008). See
		// interp/selfrefchain.go.
		return r.setLoopNameOrStop(name, it)
	}
	if r.isNameref(name) {
		// A loop whose variable is a **name reference**
		// re-points the reference rather than writing through
		// it. Measured 2026-09-15 in bash 5.3.15 and ksh93u+
		// alike: `v=1; typeset -n r=v; for r in x y; do :; done`
		// leaves `declare -n r="y"` and `v` still holding 1, and
		// `$r` inside the loop is empty because `x` and `y` are
		// names nothing has set.
		//
		// It is the one assignment that does this, and it is not
		// a rule about loops: it is the rule that aims a
		// reference — see namerefAssignmentTarget — reaching a
		// reference that is already aimed. So it is stated here
		// rather than derived, because deriving it would make
		// every other assignment re-point too.
		//
		// And a word that is no possible name **ends the loop**,
		// which is the same rule read once more: measured
		// 2026-09-17 on bash 5.3.20, `declare -n w; for w in /
		// a; do echo body; done` writes `` `/': not a valid
		// identifier ``, never runs the body, reports 1 and
		// leaves `w` unaimed — and with the words the other way
		// round the body runs once, for `a`, and the loop stops
		// at `/`. An aimed reference is no different, because
		// the loop re-points rather than writing through: `g=1;
		// declare -n u=g; for u in /` reports the same and
		// leaves `u` pointing at `g`.
		if !r.namerefTargetIsAName(it) {
			r.refuseNamerefAim(it, assignedAnyhow)
			return false
		}
		if r.refusedAsASelfAimWithNowhereToReferTo(name, it) {
			// The loop aims by the same rule `ref=ref` does, so the same
			// refusal: ksh93's `typeset -n z; for z in z` ends the shell
			// at 1 before the body.
			return false
		}
		r.setNameref(name, it)
		return true
	}
	return r.setLoopNameOrStop(name, it)
}

// forArithClause runs `for ((init; cond; post))`.
//
// It iterates on a condition rather than over a list, which is why it is a
// separate clause: the list form knows how many times it will run before it
// starts, and this one does not.
//
// An omitted condition is *true*, not false. `for ((;;))` is the endless loop
// every shell writes it as, and treating a missing expression as zero would
// have made it run no times at all — the quietest possible way to get this
// wrong.
//
// A redirection on it covers the whole loop, as it does on every other
// compound command: `for ((…)); do echo $i; done > f` puts every iteration in
// the file, unanimously among the four shells that have the construct. It
// wanted saying twice — the node had no place to keep one, so the parser left
// the operator where it stood and the *next* statement redirected nothing into
// the file, which created it empty and sent the loop's output to the terminal.
func (r *Runner) forArithClause(ctx context.Context, c *syntax.ForArithClause) error {
	return r.withRedirs(ctx, c.Redirs, func() error {
		r.status = 0
		// Each part is resolved from its text, because a part containing an
		// expansion has no tree until it runs — and the condition and the step
		// are resolved *again* every time round, since what they expand to may
		// have changed since the last one.
		//
		// Which is why the heading is cleared here and each part checks: a
		// part whose *expansion* failed leaves text the arithmetic then
		// cannot parse either, so `for (( i=$((1/0)); … ))` reported the
		// division and then a second complaint about the `i=` that was left
		// (#1215).
		r.beginHeading()
		// The three parts as the script wrote them, blanks and all: what a
		// complaint quotes back is the text of the part, and the fields are
		// trimmed for the printer's sake. See ForArithClause.PartsAsWritten.
		//
		// Then as this dialect *keeps* them, which is one dialect's answer
		// and one trim here rather than a rule each consumer remembers: the
		// trace and the complaint quote the same string, and taking blanks
		// off either end of an expression changes nothing the evaluator can
		// see. Before the expansions, which is measured — see
		// interp/arithforpart.go.
		initText, condText, postText := c.PartsAsWritten()
		initText, condText, postText = r.diag().arithForPartsKept(initText, condText, postText)
		// Whether an empty initializer or step is traced all the same. See
		// Diagnostics.TraceArithForEmptyInitializerAndStep.
		emptyTraced := r.diag().TraceArithForEmptyInitializerAndStep
		// Each part is a head of its own, counted one evaluation at a time:
		// a two-pass loop writes the initializer, three conditions, two
		// steps and two bodies. The initializer and the step are the two a
		// reading may skip when the script did not write one; the condition
		// is written or not and fires either way — see debugArithPart.
		r.debugArithPart(ctx, c, ArithInit, arithPartWritten(c.Init, initText))
		// A refused initializer is not *evaluated*, and that is all it is:
		// the loop runs on with whatever the name held before. Measured on
		// bash 5.3.15, 2026-09-14 — an action refusing the first firing of
		// `for ((i=0;i<3;i++)); do echo b$i; done` writes `b`, `b1` and
		// `b2`, the empty first one being the `i` the initializer never
		// set. An action that unwound still ends the loop.
		skippedInit := r.debugTrapSkipped()
		if r.ctl != controlNone {
			return nil
		}
		if !skippedInit {
			if _, ok := r.forArithPart(ctx, c, ArithInit, c.Init, initText, emptyTraced); !ok {
				return nil
			}
		}
		defer r.enteringLoop()()
		// After the initializer, which the field draws outside the loop.
		defer r.openRuntime("for").undo()
		named := r.headFiresOnItsExpansion()
		for {
			switch {
			case !named:
				r.debugPassOf(ctx, c, ArithCond)
			case !arithPartWritten(c.Cond, c.CondText):
				// Unwritten, and named as the `1` it stands for: `for ((;;))`
				// fires `(( 1 ))`.
				r.debugPassOf(ctx, c, ArithCond, "1")
			}
			// The condition is the one of the three parts a refusal ends the
			// loop at rather than skipping past, which is why it keeps the
			// combined test where the initializer and the step above do not.
			// Measured on bash 5.3.15, 2026-09-14: an action refusing the
			// second firing of `for ((i=0;i<3;i++)); do echo b$i; done`
			// writes nothing at all, and one refusing the fifth writes `b0`
			// alone — a loop that stops where the condition was refused
			// rather than one that runs on unconditioned.
			if r.debugTrapStopped() {
				return nil
			}
			if c.Cond != nil || c.CondText != "" {
				v, ok := r.forArithPart(ctx, c, ArithCond, c.Cond, condText, false)
				if !ok {
					return nil
				}
				if v == 0 {
					return nil
				}
			}
			// Nothing is traced for the loop itself. Its header is already
			// written down as the three arithmetic parts forArithPart
			// traces, and no shell in the panel prints anything else for it
			// — reprinting the header here gave bash a
			// `+ for ((i=0;i<2;i++))` per pass that real bash does not write.
			if err := r.runList(ctx, c.Body); err != nil {
				return err
			}
			if stop := r.loopControl(); stop {
				return nil
			}
			// The same back edge as the conditional loop above, and the same
			// reason: `for ((;;))` is the other loop whose end the shell
			// cannot see before it runs. Before the step rather than after
			// it, so a step that fails does not decide whether the job
			// settled.
			r.settleBackgroundJobAtALoopsBackEdge()
			r.debugArithPart(ctx, c, ArithPost, arithPartWritten(c.Post, postText))
			// And a refused step is the same shape as the refused
			// initializer above: not evaluated, loop carries on. Measured
			// the same day on the same loop — an action refusing the fourth
			// firing writes `b0` twice before `b1` and `b2`, the repeat
			// being the pass whose `i++` never happened.
			skippedPost := r.debugTrapSkipped()
			if r.ctl != controlNone {
				return nil
			}
			if !skippedPost {
				if _, ok := r.forArithPart(ctx, c, ArithPost, c.Post, postText, emptyTraced); !ok {
					return nil
				}
			}
		}
	})
}

// forArithPart evaluates one of the three parts of `for (( ; ; ))`.
//
// An absent part needs no special case. Its value is only ever read for the
// condition, and the caller asks about that only when there is one — which is
// what makes `for ((;;))` endless rather than a loop that never runs.
// arithPartWritten reports whether the script wrote one of the three parts at
// all, which one reading of the DEBUG heads needs and nothing else does: the
// evaluation itself has no special case for an absent part.
func arithPartWritten(tree syntax.ArithExpr, text string) bool {
	return tree != nil || strings.TrimSpace(text) != ""
}

func (r *Runner) forArithPart(
	ctx context.Context,
	c *syntax.ForArithClause,
	part CommandPart,
	tree syntax.ArithExpr,
	text string,
	emptyIsTraced bool,
) (int, bool) {
	// The part's text is read again when the loop reaches it, so a
	// substitution in it is placed from the header's line rather than from
	// the text's own first. See Runner.inArithCommandText (#3810).
	putBackLine := r.inArithCommandText(c.Pos())
	resolved, expanded, perr := r.arithTreeOver(tree, text, arithTextWritten)
	putBackLine.undo()
	if r.failedHeading() {
		// The expansion inside the part failed. Its diagnostic is written and
		// what is left of the text is not an expression, so parsing on would
		// complain a second time about a residue the script never wrote.
		return 0, false
	}
	// The part's own firing, where it fires once its text is expanded and
	// names it, and only where the script wrote one: `for (( ; i<1 ; ))`
	// fires the condition alone. See Semantics.DebugTrapHeadFiresOnItsExpansion.
	if r.headFiresOnItsExpansion() && arithPartWritten(tree, text) &&
		!r.fireTheExpandedArithPart(ctx, c, part, expanded) {
		return 0, false
	}
	// Each part is traced as an arithmetic command in its own right, which is
	// what the shells do — and in its own spelling, which is why the field is
	// not the one `(( ))` reads: zsh writes a loop header's parts bare where
	// it wraps a `(( ))` command in parentheses. An absent part is traced by
	// nobody, which is what makes `for ((;;))` silent between its iterations,
	// but for the initializer and the step where emptyIsTraced says so — see
	// Diagnostics.TraceArithForEmptyInitializerAndStep (#7117).
	if emptyIsTraced || strings.TrimSpace(expanded) != "" {
		// Traced with the blanks *after* it and not the ones before, which
		// is what both shells that keep the part whole do: measured
		// 2026-09-12 on `set -x; for (( i=0 ; i<1 ; i++ ))`, bash 5.3.15
		// writes `+ (( i=0  ))` — two blanks before the close, one after the
		// open — and zsh 5.9.2 `+zsh:1> i=0 `. ksh93 is the third answer,
		// and it is not a third trimming: the part it kept has already given
		// up one end, so nothing is taken off here and `((  i=0))` and
		// `((i++  ))` fall out of the same loop. See
		// Diagnostics.ArithForPartText.
		r.traceArithCommand(r.diag().arithForPartTraced(expanded), r.diag().TraceArithForPart)
	}
	if perr != nil {
		r.diagf("%s\n", r.diag().arithConstructFailure("((", r.diag().ParseFailure(perr)))
		r.forHeaderArithFailed()
		return 0, false
	}
	outerConstruct := r.arithConstruct
	r.arithConstruct = "(("
	v, err := r.evalArith(resolved)
	r.arithConstruct = outerConstruct
	if err != nil {
		if r.badSubscript {
			// A **subscript's** failure is not the header's, and it is given
			// up as the subscript's in the column that gives one up: see
			// Runner.badSubscriptInAnArithmeticConstruct, where `for
			// (( i=b c; … ))` is the control that keeps the prefix (#3507).
			if !r.badSubscriptInAnArithmeticConstruct(r.arithFailure(expanded, err)) &&
				!r.unspecified {
				r.forHeaderArithFailed()
			}
			return 0, false
		}
		if r.arithNounsetNamedTheParameter {
			// Not the header's failure, for the reason Runner.arithCmd gives
			// for the construct beside it: the sentence is the shell's own
			// `set -u` refusal, written bare in every column, and the shell
			// is already stopping (#3574).
			r.diagf("%s\n", r.arithFailure(expanded, err))
			return 0, false
		}
		// The part is named, the way the construct it is part of names one:
		// `((: i<1/0: division by 0` and not a bare `division by 0`, which
		// said nothing about which of the three parts had failed (#1985).
		r.diagf("%s\n", r.diag().arithConstructFailure("((", r.arithFailure(expanded, err)))
		r.forHeaderArithFailed()
		return 0, false
	}
	return v, true
}

// forHeaderArithFailed is what a C-style `for` header leaves behind once it
// has said which of its three expressions would not evaluate.
//
// The status is 1 in every column that has the construct, so only the reach is
// a question — and it is asked here rather than folded into arithCmdFailed
// because the two constructs do not cut the panel the same way: zsh stays for
// `(( 1/0 ))` and gives up the header. See
// [Semantics.ForHeaderArithmeticErrorIsFatal], where both are measured.
//
// One place for both ways the expression can fail, because both shells that
// give up do so for both — a parse that never reached the evaluator and an
// evaluation that did.
func (r *Runner) forHeaderArithFailed() {
	r.status = 1
	if r.ask(r.sem().ForHeaderArithmeticErrorIsFatal,
		"a `for (( ))` header that could not be evaluated abandoning the input") {
		// The same door `(( ))` uses, and for the same reason: the status is
		// already decided and what the dialect adds is that there is no next
		// line to read it.
		r.abandonOverArithmetic()
	}
}

// loopControl consumes a break or continue aimed at this loop, reporting
// whether the loop should stop.
func (r *Runner) loopControl() bool {
	switch r.ctl {
	case controlBreak:
		r.ctl = controlNone
		if r.ctlDepth > 1 {
			// An outer loop is the target, so the break carries on outwards.
			r.ctlDepth--
			r.ctl = controlBreak
			return true
		}
		return true
	case controlContinue:
		r.ctl = controlNone
		if r.ctlDepth > 1 {
			r.ctlDepth--
			r.ctl = controlContinue
			return true
		}
		return false
	case controlReturn, controlExit, controlAbandon:
		// `exit` ends the loop as surely as `return` does, and neither is
		// cleared here: the caller above has to see it too. Abandoning a
		// statement ends it for the same reason and is cleared in the same
		// one place, which is the top-level statement loop.
		//
		// Naming controlAbandon here is a fast exit rather than the thing
		// that stops the loop: without it the rounds still run and do
		// nothing, because stmt refuses once control flow is set. Measured
		// by mutation — the behavior is identical either way, and the
		// difference is whether a `for i in 1 2 3` spins twice for nothing.
		//
		// Leaving `exit` out was not a missing case so much as an invisible
		// one. The loop carried on, the next round found the shell refusing
		// to run anything, and `while` then fell out of its condition and set
		// the status to 0 — so `exit 3` from inside one exited 0. A `for`
		// over a finite list happened to come out right, which is why this
		// survived: the shape most scripts use hid it.
		//
		// For `exit` it is *not* only a fast exit, and which loop that is
		// true of was measured rather than assumed (#894). Dropping
		// controlExit from this case and taking a goroutine dump: `while`
		// and `until` both still finish, because loop refuses another round
		// the moment control flow is set whatever this returns, and a `for`
		// over a list runs out of list. `for ((;;))` does neither — it has no
		// guard of its own and no end of its own — so this line is the only
		// thing that stops it, and without it the shell spins in
		// forArithPart evaluating the step for ever. That is why
		// TestExitLeavesALoop runs each of its cases under a bound: the
		// arithmetic one cannot fail, it can only hang.
		return true
	}
	return false
}

// caseSubjectLine offers the line the command *before* this `case` was on as
// the one to read while the subject is expanded, and returns the call that
// takes the offer away again.
//
// Offered rather than installed, because the two readings are only ever
// distinguishable where something actually reads the line — `$LINENO` written
// in the subject, or a complaint the subject's expansion makes — and a `case
// $- in …` reads neither. Runner.lineNow is where the offer is taken up, and
// it is the only place the axis is consulted.
//
// One column does not advance its line for a `case` until the subject is
// expanded. Measured 2026-09-15 on ksh93u+ 2012-08-01 under `env -i
// PATH=/usr/bin:/bin`, with `echo a` on line 1 and `echo b` on line 2:
//
//	case $LINENO in 1) …;; 2) …;; 3) …;; esac   on line 3
//	  ksh93u+                               two
//	  bash 5.3, zsh 5.9.2, dash, bash 3.2   three
//
//	case $((1/0)) in *) :;; esac               on line 3, in a file
//	  ksh93u+      <script>: line 2: 1/0: divide by zero
//	  the others   … line 3 …
//
// It is the line of the last command that **ran**, not the `case`'s own line
// less one: with two blank lines between `echo a` and the `case` the answer is
// still 1, and after an `if` whose body ran on line 3 it is 3. Before anything
// has run at all it is 1 rather than 0 — a `case` on the first line of a file
// is `line 1` there — which is the floor below.
func (r *Runner) caseSubjectLine() func() {
	was := r.prevLine
	if was < 1 {
		// Nothing has run yet, and the counter reads 1 there rather than 0:
		// a `case` on a file's first line is `line 1` in that column.
		was = 1
	}
	held := r.caseSubjectPrev
	r.caseSubjectPrev = was
	return func() { r.caseSubjectPrev = held }
}

func (r *Runner) caseClause(ctx context.Context, c *syntax.CaseClause) error {
	// A `case` moves the register a function definition's refusals read, and
	// the *reader* above is deliberately not moved with it: the two were
	// measured to have different setters. See Runner.constructLine.
	defer r.enterLineConstruct(c.Pos())()
	// Whether the `case` is the shell's last, and whether an arm ran: the
	// EXIT trap then runs inside it, under its redirections. See
	// exittrapinthetail.go.
	tail, armRan := r.isTail(c), false
	return r.withRedirs(ctx, c.Redirs, func() error {
		err := r.caseArms(ctx, c, &armRan)
		if err == nil && tail && armRan {
			r.runExitTrapInsideTheLastCommand(ctx, c.Pos())
		}
		return err
	})
}

// caseArms is the body of caseClause, inside the `case`'s redirections: the
// subject, the patterns and the arms. armRan reports whether an arm's body
// was reached.
func (r *Runner) caseArms(ctx context.Context, c *syntax.CaseClause, armRan *bool) error {
	{
		// The subject expands but is neither field-split nor globbed, even
		// unquoted — the same exemption `[[ ]]` operands and a scalar
		// assignment value have, unanimous across the panel: a subject
		// holding only a tab still reaches [[:blank:]], `g='*'; case $g`
		// matches a literal star and never the directory listing, and a
		// value with a space in it stays one subject. The ordinary word
		// pipeline split the tab to zero fields, so the arm never fired —
		// silently, status 0.

		// The header goes out *before* the subject is expanded, which is
		// measured rather than convenient: bash traces the header as written
		// and then the commands of a substitution in it — `case $(echo a) in`
		// comes out above `echo a`, not below. The shell that shows the
		// expanded subject shows it per arm instead, from caseItemMatches.
		r.traceCaseHeader(c.Header)
		r.beginHeading()
		restore := r.caseSubjectLine()
		keep := r.failedExpansionStatusIs(failedExpansionLeavesZero)
		// Whether a substitution ran in the subject, and the one dialect that
		// keeps what it left — see caseRunsNoCommand.
		outerSubst := r.substRan
		r.substRan = false
		subject := strings.Join(r.expandWordNoSplit(c.Word), "")
		subst := caseSubstitution{}
		if r.substRan {
			subst = caseSubstitution{status: r.status, ran: true}
		}
		subjectSubst := subst
		r.substRan = outerSubst
		restore()
		failed := r.failedHeading()
		keep.undo()
		if failed {
			// Before any arm is tested, because a subject that failed is
			// empty and empty *matches*: the `""` arm fired and the shell
			// chose a branch from a value it could not compute (#1215).
			//
			// And before `r.status = 0`, which is what the r.ctl clause
			// inside failedHeading is for: a subject that raised a fatal
			// error of its own reports through r.ctl rather than through the
			// flags it reads, so `set -u; case ${NOPEV} in …` fell
			// through to the zeroing below and reported **success** for a
			// script that had stopped — where bash, ksh93 and zsh report 1
			// and dash 2. The same `${NOPEV}` in a simple command or an
			// assignment already reported it correctly, so this was the
			// `case` losing a status rather than the shell mis-numbering
			// one (#1063).
			return nil
		}
		// The head, where it fires once the subject is expanded and names it:
		// `case "a b" in` fires `[case 'a b' in]`. See
		// Semantics.DebugTrapHeadFiresOnItsExpansion.
		if r.firesOnItsExpansion(c) && !r.fireTheExpandedHead(ctx, c, subject) {
			return nil
		}
		// A case matching nothing exits 0 — but a **body** reads the status
		// the subject expansion left, not this zero.
		//
		// The two were one line, and the zero reached the body: with `wait`
		// reporting 5 above it, `case "$x" in "$p") echo $?;;` wrote 0 here
		// and writes 5 in bash 5.3.20, zsh 5.9, ksh93u+ and dash 0.5.12 —
		// unanimous, so this is the shell's own reading rather than an axis
		// (#4179). The `*)` arm is the same, and so is a body reached by a
		// `;&` fall-through: it is where the arm's commands run that
		// matters, not which arm was chosen.
		//
		// Captured after the subject is expanded, which is the half a
		// "before the case" reading gets wrong: `case $(echo x) in x) echo
		// $?;;` writes **0** in all four, because the substitution ran and
		// set it. What the body sees is simply what the last command left,
		// and the zero belongs to the construct's own result.
		before := r.status
		// A case matching nothing exits 0, and so does one whose chosen arms
		// hold no commands at all — measured, an empty body and an empty
		// `;&` chain both report 0 over a preceding failure.
		r.status = 0
		// **The arm the subject matched, and not a body a terminator reached.**
		// That looks like an omission and is measured: with the matched arm's
		// body *empty* and a `;&` carrying the run into the next one,
		// bash 5.3.20 and ksh93u+ hand that next body the 5, and zsh 5.9
		// hands it 0. The panel splits there, so this shell keeps the answer
		// it already had for that shape in every dialect rather than picking
		// one — see the note on the terminator loop below.
		for i, item := range c.Items {
			matched, ok := r.caseItemMatchedNoting(item, subject, &subst)
			if !ok {
				return nil
			}
			if !matched {
				continue
			}
			// The subject and this arm's pattern are behind us. See
			// headerhandler.go.
			r.holdAHeaderHandlerForACommand()
			// Hand the body the status it would have seen with no `case`
			// around it.
			//
			// Unconditionally, and an empty body is not an exception needing
			// a guard here: Runner.runList already answers 0 for a body
			// written as nothing, for its own measured reason. A
			// `len(item.Body) > 0` test was here and was dead — the mutant
			// that removes it changes no measured row.
			r.status = before
			*armRan = true
			if r.isTail(c) && item.Term != syntax.TokSemiAmp && item.Term != syntax.TokDSemiAmp &&
				item.Term != syntax.TokSemiPipe {
				// The arm is the shell's last, where nothing runs after it.
				// See unforkedtail.go.
				r.handTail(item.Body)
			}
			if err := r.runList(ctx, item.Body); err != nil {
				return err
			}
			if len(item.Body) == 0 && subjectSubst.ran && r.caseRunsNoCommand() {
				// An empty arm keeps the subject's substitution status in
				// the one dialect that keeps it. See caseRunsNoCommand.
				r.status = subjectSubst.status
			}
			// The matched body has run; from here the terminators drive,
			// and every arm reached is honored in turn. `;;` stops. `;&`
			// runs the next body without testing its pattern. `;;&` keeps
			// testing the *later* patterns, which is the narrower thing it
			// means and the reason it is a separate operator rather than a
			// spelling of `;&`. Honoring only the matched arm's terminator
			// ran one extra body and stopped, so a three-link `;&` chain
			// dropped its third body and a `;&` into a `;;&` never went
			// back to matching.
			at := i
			for {
				switch c.Items[at].Term {
				case syntax.TokSemiAmp:
					at++
					if at == len(c.Items) {
						return nil
					}
				case syntax.TokDSemiAmp, syntax.TokSemiPipe:
					at++
					for at < len(c.Items) {
						matched, ok := r.caseItemMatched(c.Items[at], subject)
						if !ok {
							return nil
						}
						if matched {
							break
						}
						at++
					}
					if at == len(c.Items) {
						return nil
					}
				default:
					return nil
				}
				// No hand-off here: a body a `;&` or `;;&` reached runs
				// with whatever the arms before it left, which is what this
				// shell has always done and is the shape the panel disagrees
				// about. Deliberately not the line above.
				if err := r.runList(ctx, c.Items[at].Body); err != nil {
					return err
				}
			}
		}
		// No arm matched, and that is 0 whatever the patterns' own
		// substitutions left: measured 2026-10-16, `case a in $(false)) echo
		// m ;; esac; echo $?` writes 0 in zsh 5.9.2, bash 5.3.20, dash 0.5.12
		// and BusyBox ash 1.37.0, and so does `case a in b|$(false)) …`. The
		// zero above was written before the patterns were expanded, so the
		// last of their substitutions overwrote it (#6710). The one dialect
		// that keeps the last substitution's status is caseRunsNoCommand's.
		r.status = 0
		if subst.ran && r.caseRunsNoCommand() {
			r.status = subst.status
		}
		return nil
	}
}

// caseItemMatched tests one item's patterns against the subject and reports
// separately whether they could be read at all.
//
// A pattern is a heading: it is expanded before the construct decides what to
// run, and a `case` that cannot read one has no more business choosing an arm
// than one that cannot read its subject. So it is cleared and judged with the
// same pair — beginHeading and failedHeading — and the clearing is per item
// for the reason a simple command clears per command: the item before this one
// may have left a flag set, and a pattern is only answerable for its own
// failure.
//
// Measured 2026-09-07, `env -i PATH=/usr/bin:/bin` with a scratch HOME,
// ZDOTDIR and HISTFILE, over a script file: `case abc in $((1/0))) printf
// hit;; *) printf miss;; esac` runs **no arm** in bash 5.3.15, dash, ksh93u+
// or zsh 5.9.2, and ran `*)` here at status 0 — the diagnostic printed and
// then a branch fired that no shell would have fired. Unanimous over the
// three routes a pattern can fail by: a bad substitution, an unset name under
// `set -u`, and a division by zero.
//
// Which of them the *script* survives is the fatal-error axis, and it is
// answered where it always was: `case` is a site on it and not a question of
// its own.
// caseSubstitution is the status the last command substitution of a `case`
// header left, and whether one ran at all.
type caseSubstitution struct {
	status int
	ran    bool
}

// caseItemMatchedNoting is caseItemMatched, noting the status a substitution
// in the item's patterns left.
func (r *Runner) caseItemMatchedNoting(
	item *syntax.CaseItem,
	subject string,
	subst *caseSubstitution,
) (matched, ok bool) {
	outer := r.substRan
	r.substRan = false
	matched, ok = r.caseItemMatched(item, subject)
	if r.substRan {
		*subst = caseSubstitution{status: r.status, ran: true}
	}
	r.substRan = outer
	return matched, ok
}

// caseRunsNoCommand is whether a `case` that runs no command of its own ends
// on the status its header's last command substitution left, rather than on
// 0. See Semantics.CaseWithoutACommandKeepsTheSubstitutionStatus.
func (r *Runner) caseRunsNoCommand() bool {
	return r.ask(r.sem().CaseWithoutACommandKeepsTheSubstitutionStatus,
		"a `case` that runs no command ending on its substitutions' status")
}

func (r *Runner) caseItemMatched(item *syntax.CaseItem, subject string) (matched, ok bool) {
	// Defensive rather than load-bearing, and that is measured: a mutant
	// that drops this clearing survives, because every route that could
	// leave one of the flags set from an earlier item or from a body it ran
	// also sets control flow, which the check below catches first. It stays
	// because the rule this function states — a pattern answers for its own
	// failure — is the one a reader will assume, and because a site that
	// stops setting control flow would otherwise turn a stale flag into a
	// refused pattern.
	r.beginHeading()
	defer r.failedExpansionStatusIs(failedExpansionLeavesZero).undo()
	matched = r.caseItemMatches(item, subject)
	// A pattern the dialect rejects outright, or one whose failure was fatal
	// on its own, stops the arms here rather than being reported once per
	// remaining item. That is the r.ctl clause inside failedHeading, which
	// used to be written out beside this call and beside the subject's.
	return matched, !r.failedHeading()
}

func (r *Runner) caseItemMatches(item *syntax.CaseItem, subject string) bool {
	// The one dialect that traces an arm prints the patterns it *reached*,
	// which is the same accounting `[[ ]]` keeps: measured, `case a in
	// $(echo a)|$(echo b))` traces `case a (a)` in zsh 5.9.2 and runs only
	// the first substitution, where the arm `ab|abc` against `abc` traces
	// `case abc (ab | abc)`. So the list is built as the loop goes rather
	// than up front, and nothing is expanded that the match did not need.
	tracing := r.tracing() && r.diag().TraceCaseHeader == TraceCaseArm
	var tried []string
	patterns := item.Patterns
	if len(patterns) > 1 && r.ask(r.sem().CaseTriesTheLastAlternativeFirst,
		"a `case` arm's patterns tried from the last") {
		// Last first, and still expanded only as each is reached. See
		// Semantics.CaseTriesTheLastAlternativeFirst.
		patterns = slices.Clone(patterns)
		slices.Reverse(patterns)
	}
	for _, p := range patterns {
		// A pattern is a word: unquoted it is a pattern, quoted a literal,
		// and only the spans still know which.
		pat, written := r.patternOfTracedArm(p, subject, tried, tracing)
		if tracing {
			tried = append(tried, pat)
		}
		if written != "" {
			// Something was written into the middle of the open line, and
			// it was a complaint rather than a child's trace: the expansion
			// failed. The line is finished where it stands — `)` and its
			// newline — unless the failure ended the shell, which leaves it
			// as it is. Measured 2026-10-04 on zsh 5.9.2: `case a in
			// $((1/0))) ;; esac` traces `+zsh:1> case a (`, the complaint,
			// and `)`, and `${x?boom}` there ends at the complaint.
			if r.ctl == controlNone {
				r.traceCaseArmRest(subject, tried, written)
			}
			return false
		}
		if r.matchPatternR(pat, subject, patternInACaseArm) {
			if tracing {
				r.traceCaseArm(subject, tried)
			}
			return true
		}
	}
	if tracing {
		r.traceCaseArm(subject, tried)
	}
	return false
}

// patternOfTracedArm is patternOf for an arm being traced, with the arm's
// line open while the pattern expands.
//
// The line is written as the patterns are reached, so a substitution in one
// that traces lines of its own writes them into the middle of it. Measured
// 2026-10-04 on zsh 5.9.2, `set -x; case a in b|$(echo a)) : ;; esac` traces
//
//	+zsh:1> case a (b+zsh:1> echo a
//	+zsh:1> case a (b | a)
//
// — the line so far, then the child's own, then the whole line. The open line
// is the one an assignment list keeps for the same reason, and a child writes
// its copy ahead of its first trace line. See interp/xtraceopenline.go.
//
// written is the part of the line a complaint made it write, and empty where
// nothing did — a child writes its own copy and leaves this one open.
func (r *Runner) patternOfTracedArm(
	p *syntax.Word,
	subject string,
	tried []string,
	tracing bool,
) (pat, written string) {
	if !tracing {
		return r.patternOf(p), ""
	}
	shown := make([]string, len(tried))
	for i, t := range tried {
		shown[i] = r.tracePattern(t)
	}
	opened := r.tracePrefix() + "case " + subject + " (" + strings.Join(shown, " | ")
	line := r.openTraceLineCarryingTheInherited(opened)
	outer := r.openTrace
	r.openTrace = line
	defer func() { r.openTrace = outer }()
	pat = r.patternOf(p)
	if line.pending == "" {
		written = opened
	}
	return pat, written
}

// isPlainFuncName reports a name POSIX would call one — the shape every
// dialect defines without a word.
func isPlainFuncName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return s != ""
}

func (r *Runner) funcDecl(c *syntax.FuncDecl) error {
	if r.diag().FunctionDefinitionRefusalIsLocatedWhereTheShellWasReading && c.HasBody() {
		// A definition's own complaints are located where the shell's own
		// counter last stood rather than where the name was written — the
		// shell has read the whole definition before it runs any of it. Put
		// back on the way out, the way every other line shift in this tree
		// is: nothing here runs the body, so this reaches the definition's
		// refusals and nothing else. See
		// Runner.functionDefinitionRefusalLine for the three terms and the
		// shapes each was measured on.
		was := r.line
		r.line = r.functionDefinitionRefusalLine(c)
		defer func() { r.line = was }()
	}
	if c.RefusedName != "" {
		// The grammar read a word where a name belonged and left the check
		// to here, which is the stage two of the panel answer at — see
		// syntax.Dialect.FunctionNameCheckedWhenTheDefinitionRuns. Nothing
		// is defined and the word is named as it was written.
		r.refuseFuncName(c.RefusedName)
		return nil
	}
	if len(c.AlsoNamed) > 0 {
		// One body under several names — `function clipcopy clippaste { … }`
		// — which is one definition per name and not one function with two.
		// Each entry is its own declaration carrying its own Name, so `$0`
		// inside the body is the name that was *called*, which is the whole
		// reason a script writes this instead of two definitions with the
		// same text.
		//
		// The list is dropped from each copy, so this recursion is one level
		// deep however many names were given.
		one := *c
		one.AlsoNamed = nil
		if err := r.funcDecl(&one); err != nil {
			return err
		}
		for _, name := range c.AlsoNamed {
			// A name the dialect refuses is fatal at the name that carried
			// it, so the names after it are not defined either — the same
			// place the script would have stopped had it written them out.
			if r.ctl != controlNone {
				return nil
			}
			also := *c
			also.AlsoNamed = nil
			also.Name, also.NameWord = name.Name, name.Word
			if err := r.funcDecl(&also); err != nil {
				return err
			}
		}
		return nil
	}
	if c.NameWord != nil {
		// The name was written with an expansion in it, so it is not text
		// until now. Expanded once, here, at the *definition*: measured on
		// zsh 5.9.2, `w=foo; _p_${w}() { … }; w=bar` leaves `_p_foo` defined
		// and `_p_bar` not found, so the name is fixed when the definition
		// runs and never looked at again.
		//
		// The word may produce several names, and each one is a definition
		// of its own — `set -- x y; _p_$@() { … }` defines `_p_x` and `y`
		// there. It may also produce none, which defines nothing.
		named := *c
		named.NameWord = nil
		names := r.expandWord(c.NameWord)
		if r.ctl != controlNone {
			// The expansion refused, and a refused expansion is not an empty
			// one: a pattern that matched nothing comes back as *itself*
			// here, so carrying on would define a function called
			// `nomatch?zz` at status 0 one line under the shell's own
			// `no matches found: nomatch?zz`. Measured on zsh 5.9.2,
			// 2026-09-25: the definition ends the script at 1 and defines
			// nothing, where the same word as a command's argument ends it
			// at 1 as well — the status is the give-up's either way and the
			// declaration must not overwrite it. See
			// syntax.Dialect.FunctionNameIsFilenameGenerated (#4437).
			return nil
		}
		for _, name := range names {
			one := named
			one.Name = name
			if err := r.funcDecl(&one); err != nil {
				return err
			}
		}
		return nil
	}
	// A name the grammar admitted may still be one this dialect refuses to
	// define: ksh93 parses `f-g()` and stops the script at the definition,
	// with a different sentence for a dot — a discipline function is its own
	// concept there and `a.b` does not name one.
	//
	// A dotted name is asked one question first, because in the column that
	// refuses these the refusal is about the *suffix*: `function g.get` is a
	// discipline for the variable `g` and defines, where `function ns.thing`
	// is the invalid one. Refusing both is what made this the issue it was —
	// the diagnostic and its fatality were already right and the set of
	// names they fired on was four suffixes too wide (#3033). See
	// interp/discipline.go.
	if !isPlainFuncName(c.Name) && !r.definesADiscipline(c.Name) &&
		r.ask(r.sem().PunctuatedFunctionNameIsRefused, "a function name carrying punctuation being refused") {
		wording, fallback := r.diag().FunctionNameInvalid, "%[1]s: invalid function name"
		if strings.ContainsRune(c.Name, '.') && r.diag().FunctionNameDiscipline != "" {
			wording, fallback = r.diag().FunctionNameDiscipline, "%[1]s: invalid discipline function"
		}
		r.fatal("%s\n", Wording(wording, fallback, c.Name))
		return nil
	}
	// And a name that **is** a name and is a special builtin, which one
	// column refuses in POSIX mode and every column takes outside it. Behind
	// the punctuation check above, because a name carrying punctuation is
	// not one of the roster's and the two refusals cannot both fire.
	if r.IsSpecialBuiltinHere(c.Name) &&
		r.ask(r.sem().SpecialBuiltinNameIsNotAFunctionName,
			"a function named after a special builtin being refused") {
		// 2 rather than the dialect's generic fatal status, which is 1 in
		// the one column that makes this refusal — the same split
		// condUnknown records, and written here for the same reason: the
		// number is the refusal's and not the shell's. Measured 2026-09-18,
		// `set -o posix; export() { :; }; printf b` prints nothing and exits
		// 2 where the same shell's ordinary fatal error exits 1.
		r.diagf("%s\n", Wording(r.diag().FunctionNameIsASpecialBuiltin,
			"%[1]s: is a special builtin", c.Name))
		r.endTheScriptAt(2)
		return nil
	}
	if r.unspecified {
		r.status = 2
		return nil
	}
	// A frozen function is not redefined, which is the other half of
	// `readonly -f` having any effect at all: without it the letter was
	// accepted, nothing was recorded, and the definition landed at status 0
	// where bash reports and refuses (#3192). Behind the name checks above,
	// because a name this dialect will not define is refused for being that
	// name whatever the table holds.
	if r.readonlyFunctionRedefined(c.Name) {
		return nil
	}
	// A definition written inside a `namespace NAME { … }` body is stored
	// under the member name, which is what the reference lists back:
	// measured, `namespace ns { f(){ :; }; }; typeset +f` writes `.ns.f()`.
	// Here rather than at the top of this function, because the name checks
	// above judge the word the script wrote — a dotted name is refused in
	// this dialect and the member's dot is not the script's.
	//
	// A copy, because the declaration is the parser's tree and this shell is
	// a library: the name it is *stored* under is the runner's business.
	// Everything below reads the stored name from it, which is the point —
	// the region a call runs in is read back off it. See
	// interp/namespace.go.
	if member := r.namespaceFuncName(c.Name); member != c.Name {
		named := *c
		named.Name = member
		c = &named
	}
	displaced := r.funcs[c.Name]
	r.setFunc(c.Name, c)
	r.definedOverAWithdrawal(c.Name)
	// A definition replaces the body, and the trace mark belonged to the
	// body: measured on zsh 5.9.2, `functions -t f; f() { print B }; f`
	// writes a bare `B`. See interp/functiontrace.go.
	if !r.redefinesTheRunningBody(c.Name) {
		r.forgetFunctionTrace(c.Name)
	}
	// And whether the dialect defined it or the script did, which decides
	// whose voice its diagnostics carry — see prelude.go.
	r.preludeDefined(c.Name, c)
	// Where it was defined, which is the file its frame reports — a function
	// declared in a sourced library and called from the script names the
	// library, not the script — and the line offset the text it was read
	// from was running at, which its body goes on being numbered from when
	// it is called later. See funcOrigin.
	r.recordFunctionOrigin(c.Name, r.originHere())
	// And whatever a dialect wants told about a definition, which is a
	// different question from where it came from: one shell marks every
	// function defined inside an emulation so that the emulation is
	// re-entered whenever it is later called. See AtFunctionDefinition.
	r.functionDefined(c.Name)
	// And, in the dialect that reads a function name as a condition, the
	// definition *is* the trap — see trapfunction.go. After the tables
	// above, because binding it looks the function up by name.
	r.bindTrapFunction(c.Name, displaced)
	if r.unspecified {
		// The dialect has not said whether a `TRAP…` name is a handler, and
		// the definition is exactly the thing that turns on the answer.
		r.status = 2
		return nil
	}
	r.status = 0
	return nil
}

// pushScope opens a variable scope, and popScope closes it: the declarations
// made inside one are put back as it closes, in the order they displaced
// things.
//
// The pair is factored out of the call below because a function call is not
// its only user. In one of the two columns that have the spelling a `${ …; }`
// body is a variable scope too — see
// Semantics.CurrentShellSubstitutionBodyIsAScope and
// Runner.currentShellSubst — and the shape this repository keeps finding bugs
// in is a second copy of a long unwind written beside the first, so the scope
// half is one function and the call keeps the rest.
//
// What is *not* in here is everything a call does around its scope: the
// frame, the positional parameters, the trap table, the option table, the
// `getopts` cursor, the enclosing calls' sealed declarations. Their restores
// are still run from popScope, because they are keyed on the scope and each
// is a no-op for a scope that never took them — a body that is not a call
// takes none of them, so the one unwind serves both without asking which it
// is unwinding.
func (r *Runner) pushScope(keyword bool) *scope {
	sc := r.spares.takeScope()
	sc.keyword, sc.owner, sc.spares = keyword, r, &r.spares
	r.scopes = append(r.scopes, sc)
	return sc
}

// popScope closes the scope pushScope opened. See pushScope.
func (r *Runner) popScope(sc *scope) {
	// Put back what the declarations in this scope displaced, one name at a
	// time and in whatever order they were made: the records are keyed by
	// name, so order does not matter.
	//
	// Through the same helper `unset` reaches when it takes a *caller's*
	// local away — see unsetenclosinglocal.go. The two undo the identical
	// shadow, and this unwind is exactly the shape a second copy goes stale
	// in: it grew from two tables to thirteen an assignment at a time, and
	// every one of those additions would have had to be made twice.
	//
	// Into a list the runner keeps for this, taken off it for the length of
	// the unwind so that a return the unwind itself runs — an assignment's
	// action is shell code — makes a list of its own rather than writing over
	// this one.
	shadowed := sc.shadowedNames(r.spares.names)
	r.spares.names = nil
	// And what those names resolve to *before* the unwind, for the ones
	// whose assignment does something: the restore moves a value with
	// nothing being written, and that is a message the store cannot send.
	// See interp/restoredassignment.go.
	beforeRestore := r.restoredActionValues(shadowed)
	for _, name := range shadowed {
		r.restoreShadowedName(sc, name)
	}
	// And the half of the `getopts` position a declaration of OPTIND
	// displaced, which lives here for the reason the traps below do: it is
	// the substrate's state rather than a dialect's.
	//
	// Ahead of the hooks, and the order is load-bearing: a dialect that
	// gives *every* call its own cursor registers its restore on the way in,
	// so a declaration made inside the body is the inner of the two and has
	// to be unwound first. Run it after the hooks and the call's own restore
	// is overwritten by the declaration's.
	r.restoreGetoptsCursor(sc)
	// And whatever a dialect asked to have run when this call unwinds, in
	// reverse order of registration, before the scope is dropped: the last
	// thing registered is the innermost, the same order a defer stack has.
	for i := len(sc.onReturn) - 1; i >= 0; i-- {
		sc.onReturn[i]()
	}
	// And the traps this call displaced while its dialect was scoping them
	// to the function — see localtraps.go. Not an onReturn hook, because
	// the store is the substrate's rather than a dialect's: what a `trap`
	// command writes lives here, so what puts it back lives here too.
	//
	// The position is not load-bearing, and that is the point rather than
	// an admission: EXIT is deliberately not one of these, so this and the
	// block below touch different state and neither can overtake the
	// other. Include EXIT and the order becomes load-bearing at once —
	// this would put the caller's EXIT trap back before that block could
	// tell whether the call had installed one of its own, and a function's
	// EXIT trap would stop firing.
	r.restoreLocalTraps(sc)
	// And the option table the call was handed, in the shell that gives a
	// `function`-word body one of its own. After the dialects' hooks above
	// for the same reason the traps are: the one dialect that scopes options
	// through those hooks is a different shell from this one, so the two
	// restores never run over the same call — but were they ever to, the
	// inner registration would have to unwind first.
	r.restoreTheOptionTable(sc)
	// And the enclosing calls' declarations, which come back holding
	// whatever this body wrote to the shell's own names underneath them.
	// After this scope's own restore above, so the name it declared is the
	// caller's again before the caller's is put back over it.
	// And the private ones, ahead of the whole-scope seal below: the narrower
	// seal went up second, so it is the inner of the two and comes off
	// first. The two never stand over one call as things are — the dialect
	// that has a private word hands its caller's locals down, and the one
	// that seals them has no such word — but an order that is only right by
	// accident is the kind that stops being right.
	r.unsealPrivateNames(sc)
	r.unsealCallerLocals(sc)
	r.scopes = r.scopes[:len(r.scopes)-1]
	// And a bad name a `local` took without a word is refused now, where
	// the call gives back what it declared. See
	// Semantics.LocalBadNameWithAValueIsRefusedAtTheReturn.
	r.refuseTheBadNamesHeldForTheReturn(sc)
	// And the message for every name the unwind moved, last of all: an
	// action that reads the name back has to see what the caller sees, and
	// the enclosing declarations above are the final word on that.
	r.speakRestoredAssignments(beforeRestore, shadowed)
	// And the scope's records go back for the next call to write into, last
	// of all because everything above reads them, and the list of names with
	// them. See scopespares.go.
	r.releaseScopeTables(sc)
	if cap(shadowed) > 0 && cap(shadowed) <= maxScopeSpares {
		clear(shadowed)
		r.spares.names = shadowed[:0]
	}
}

// shadows reports whether a declaration in this scope has taken a copy of the
// name — the question "is this name local *here*", asked of one scope.
//
// The three value records and not the attribute records, because a shadow is
// what those three hold: an attribute is saved beside a value and never on its
// own. See Runner.shadow, which writes all of them together.
func (sc *scope) shadows(name string) bool {
	return sc.holds(recValue|recArray|recAssoc, name)
}

// restoreShadowedName puts one name back the way the scope found it and
// forgets the records, which is the whole of what a scope's exit does for a
// name — and the whole of what `unset` does to a caller's local, which is the
// other caller. See popScope and unsetenclosinglocal.go.
//
// The order within the name is the order the phases ran in when this was
// thirteen loops over thirteen maps, because that order was measured into
// place: the value first, then the tables, then the attributes the shadow
// displaced, then the records about how the value came to be.
func (r *Runner) restoreShadowedName(sc *scope, name string) {
	rec := sc.record(name)
	if rec == nil {
		return
	}
	// A shadow that saved nothing, over a name the call left holding at most
	// a plain value, is put back by taking the value away: every other step
	// below would find nothing to undo. See emptyshadow.go.
	if r.emptyShadowReturnsPlainly(rec, name) {
		r.returnAnEmptyShadow(rec, name)
		return
	}
	if rec.holds(recValue) {
		if rec.bit(recValue) {
			r.varsPut(name, rec.value)
		} else {
			r.varsDel(name)
		}
		// And the name stops being one a *declaration* gave its value to,
		// which is measured rather than tidiness: the shell that reads a
		// declaration as setting the name leaves the caller's an empty
		// export once a function has declared a local of it, where before
		// the declaration it was told to no child at all. Putting the
		// record back instead kept it silent, which no shell does.
		r.attrClear(name, attrDeclaredEmpty)
		// And the parameter that takes names out of a pathname expansion
		// follows the value the restore put back, which is what makes a
		// `local` of it last exactly as long as the call. See
		// interp/ignorednames.go.
		r.ignoredNamesRestored(name)
		rec.drop(recValue)
	}
	if rec.holds(recArray) {
		if rec.bit(recArray) {
			r.arraysPut(name, rec.array)
		} else {
			r.arraysDel(name)
		}
		rec.drop(recArray)
	}
	if rec.holds(recAssoc) {
		if rec.bit(recAssoc) {
			r.ownAssocs()
			r.assocsPut(name, rec.assoc)
		} else {
			r.dropAssocTable(name)
		}
		rec.drop(recAssoc)
	}
	// And the member namespace, before the records below: what the call left
	// under the prefix goes, and the compound mark the caller's name carried
	// comes back. The members themselves are names of their own in this same
	// list. See compoundlocal.go.
	if r.memberNamesInUse {
		r.restoreCompoundNamespace(sc, name)
	}
	// And how the caller's compound value had come to be, which is restored
	// with the tables rather than left as the local declaration set it. See
	// compounddeclaredonly.go.
	if rec.holds(recDeclaredOnlyBefore) {
		if rec.bit(recDeclaredOnlyBefore) {
			r.compoundDeclaredOnly(name)
		} else {
			r.compoundWasAssigned(name)
		}
		rec.drop(recDeclaredOnlyBefore)
		// And the third state with it, for the reason the note above gives:
		// a local array emptied inside the call must not leave the caller's
		// name reading as one that has lost its elements.
		r.attrPut(name, attrHeldAnElement, rec.holds(flagHeldAnElementBefore))
		r.attrPut(name, attrScalarUnderTheArrayLetter, rec.holds(flagScalarHeldBefore))
		rec.has &^= flagHeldAnElementBefore | flagScalarHeldBefore
	}
	// And the frozen attribute, which goes both ways: a name the declaration
	// shadowed is frozen again, so a function cannot thaw one for good, and
	// a name the declaration *froze* is writable again, because the
	// attribute a `local -r` adds is the call's and lasts as long as it.
	if rec.holds(recSavedReadonly) {
		if rec.bit(recSavedReadonly) {
			r.attrSet(name, attrReadonly)
		} else {
			r.attrClear(name, attrReadonly)
		}
		rec.drop(recSavedReadonly)
	}
	// And the hide-in-scope attribute, which goes both ways for the reason
	// the frozen one does: a name the declaration shadowed carries again
	// whatever it carried, and one this call hid — or un-hid with `+h` — is
	// back to the outer answer. See hideinscope.go.
	if rec.holds(recSavedHideInScope) {
		if rec.bit(recSavedHideInScope) {
			r.attrSet(name, attrHideInScope)
		} else {
			r.attrClear(name, attrHideInScope)
		}
		rec.drop(recSavedHideInScope)
	}
	// And the record of whether the shadow itself was a hidden one, which
	// nothing puts back — it describes a binding that is going away — but
	// which has to stop answering for the name the moment it does. See
	// Runner.shadowIsHidden, which reads the innermost scope that shadowed.
	rec.drop(recHiddenShadow)
	// And the producer a hidden shadow suspended, which is the half of the
	// letter that makes the local an ordinary parameter: the name is the
	// shell's own again the moment the call returns. See hideinscope.go.
	r.resumeProducer(sc, name)
	// And every other attribute the declaration displaced, which goes both
	// ways for the reason the frozen one does — see localattributes.go.
	if rec.holds(recAttrs) {
		r.restoreAttributes(name, rec.attrs)
		rec.drop(recAttrs)
	}
	// And what a produced parameter was last assigned, which goes both ways
	// for the reason the frozen attribute does: the outer name answers from
	// whatever message it had left for its producer, and one this call left
	// goes away with the call. See recAssigned.
	if rec.holds(recAssigned) {
		if rec.bit(recAssigned) {
			if r.assigned == nil {
				r.assigned = map[string]string{}
			}
			r.assigned[name] = rec.assigned
		} else {
			delete(r.assigned, name)
		}
		rec.drop(recAssigned)
	}
	// And the export attribute, where the dialect took it off for the local:
	// the outer name goes back to whatever the shell had recorded about it,
	// including having recorded nothing.
	if rec.holds(recExported) {
		if rec.bit(recExported) {
			r.exportedPut(name, rec.exportedOn)
		} else {
			r.exportedDel(name)
		}
		rec.drop(recExported)
	}
	// And whether `unset` had hidden the name, which a hiding `local` set
	// for the function's duration: put back what was true at the shadow.
	if rec.holds(recRemovedBefore) {
		if rec.bit(recRemovedBefore) {
			r.attrSet(name, attrRemoved)
		} else {
			r.attrClear(name, attrRemoved)
		}
		rec.drop(recRemovedBefore)
	}
}

// callFunc runs a function body with the arguments as its positional
// parameters.
//
// The parameters are saved and restored rather than copied into a new runner,
// because a function shares the shell's variables — the scoping is dynamic,
// and `local` is what carves out an exception. `local` is not here yet.
func (r *Runner) callFunc(ctx context.Context, fn *syntax.FuncDecl, args []string) error {
	return r.callFuncAs(ctx, fn, fn.Name, args)
}

// callFuncAs is callFunc with the name the call is *known by* given
// separately, for the one caller where it is not the function's own: a math
// function runs an implementation registered under another name.
//
// The two names go to different places, and that split is measured rather
// than chosen. `$0` inside the implementation is the *registered* name —
// `functions -M mf 0 3 g; : $(( mf(1,2,3) ))` leaves `$0` as `mf` — so the
// frame carries that one, which is what innermostCall reads. A diagnostic
// from inside the body names the *implementation*: the same call with a
// missing command in `g` reports `g: command not found: …`, not `mf:`, so
// r.inFunc keeps the function's own name and so does the prelude-speaker
// check and the recursion bound. The file the body is remembered as coming
// from is the implementation's too, because that is where its lines are.
func (r *Runner) callFuncAs(ctx context.Context, fn *syntax.FuncDecl, name string, args []string) error {
	return r.callFuncInPlace(ctx, fn, name, args, nil)
}

// inPlaceCall is what a call knows about a body that no function table holds.
//
// A nameless function is defined and run in one place, so the two things
// every other call looks up by name — where the body was written, and what
// its own lines are counted from — are facts about the moment instead. They
// travel together because they are one answer taken at one instant, and a
// call that carried the origin without the numbering would report a file the
// lines do not belong to.
type inPlaceCall struct {
	// origin is where the body was written, which the table would have
	// answered for a name. See Runner.originHere.
	origin funcOrigin
	// numberFrom is the line the body's own numbering is measured against,
	// where that is not the definition's. Nil is the definition's, which is
	// every bracketed body. See interp/anonfunc.go for the spelling that
	// sets it and why only one of the two does.
	numberFrom *int
}

// callFuncInPlace is callFuncAs for a body the function table does not hold:
// the origin and the body's own numbering are given rather than looked up.
//
// One construct needs them. A nameless function is defined and run where it
// stands, so its frame reports the file the construct was written in and not
// the shell's own name (#5084); and the spelling whose body was written
// **without brackets** is not renumbered — `() print -r -- "$LINENO"` on
// line 2 answers 2 where `() { print -r -- "$LINENO" }` answers 0, measured
// 2026-09-28 on zsh 5.9.2 (#5080). The definition's own line is still the
// construct's — the frame reports it, and `$funcsourcetrace` reads it back —
// so the numbering moves and that does not, which is why they are two values
// here and one everywhere else.
//
// nil is "look both up", which is every other call.
func (r *Runner) callFuncInPlace(ctx context.Context, fn *syntax.FuncDecl, name string,
	args []string, inPlace *inPlaceCall,
) error {
	var numberFrom *int
	if inPlace != nil {
		numberFrom = inPlace.numberFrom
	}
	// First so that it runs last, once the call has been unwound. See
	// Runner.endLocalLoops.
	defer r.endLocalLoops(r.localLoops)
	// And an `exit` in the body, in the dialect that leaves the call's frame
	// before its EXIT trap: once the frame is popped and the trap the call
	// held is back, under the redirections the caller wrote around the call.
	// See Runner.runExitTrapWhereTheExitWasWritten.
	defer r.runExitTrapWhereTheExitWasWritten(ctx)
	// The bound a script may have moved, asked before the shell's own: a
	// script that set one is asking for a refusal well short of the ceiling
	// below, and the two say different things and give up different amounts of
	// the input. See Runner.refuseFunctionNesting.
	if r.refuseFunctionNesting(fn.Name) {
		return nil
	}
	// A function call holds a job slot, where a command does — a named one:
	// `() { sleep 1 & jobs }` is [1] in zsh 5.9.2, measured 2026-10-02, and
	// `() { if true; then sleep 1 & jobs; fi }` is [2]. See
	// Semantics.ACommandHoldsAJobSlot.
	//
	// Not a call the editor or the prompt loop makes between commands, which
	// holds nothing and leaves its body to hold as a typed line would. See
	// Runner.BetweenCommands.
	betweenCommands := inPlace == nil && r.callsHoldNoSlot
	if inPlace == nil {
		switch {
		case betweenCommands:
			r.callsHoldNoSlot = false
			defer func() { r.callsHoldNoSlot = true }()
		case r.callsNestASlot:
			// Called while a command runs, which takes a number of its own
			// inside one that holds one. See Runner.whileACommandRuns.
			r.callsNestASlot = false
			defer func() { r.callsNestASlot = true }()
			if hold, ok := r.holdACommandsJobSlot(true); ok {
				defer hold.release()
			}
		default:
			if hold, ok := r.holdACommandsJobSlot(false); ok {
				defer hold.release()
			}
		}
	}
	if r.depth >= maxDepth {
		r.diagf("%s: too deeply nested\n", fn.Name)
		r.status = 1
		return nil
	}
	// A body is one entry on the stack of what the shell is inside, pushed
	// after both refusals so that a call which never happens is not recorded
	// as one. See interp/evalcontext.go.
	defer r.enterEvalContext(EvalContextFunctionBody)()
	// And the word a dialect asked to stand over the next body it calls,
	// taken by this call and no later one. See CallNextBodyAs.
	if r.nextBodyContextSet {
		c := r.nextBodyContext
		r.nextBodyContextSet = false
		defer r.enterEvalContext(c)()
	}
	// Where the call was made, for the line the shell is back at once it
	// returns. Read before anything moves into the body.
	calledAt := r.line
	// A `return` in this body is the *function's* and is read the ordinary
	// way, even where a trap action is what called it — measured, the same
	// bare `return` answers the function's last command there and the
	// handler's entry status when it is written in the action itself. See
	// Semantics.TrapReturnStatus.
	//
	// Put back by the one deferred restore below, with the frame, the line,
	// the namespace, the execution unit, the loop floor and the tested
	// context: see callFuncInPlace's plain restores.
	savedOwnBody := r.trapActionOwnBody
	r.trapActionOwnBody = false
	saved, savedIn, savedLine := r.Params, r.inFunc, r.funcLine
	// The list the body is given is a list of its own, so what a `set` in
	// the body replaces is that one — which is why the mark travels with the
	// list rather than standing for the shell. Measured on both bash builds:
	// a sourced file whose `set` runs inside a function it calls gets the
	// caller's parameters back, where the same `set` at the file's own level
	// stands. See Semantics.DotSetCancelsTheRestore.
	savedReplaced := r.paramsReplacedBySet
	r.paramsReplacedBySet = false
	// Entered before the location moves into the body, because the frame
	// records where the call was made *and what it was made inside* — see
	// pushFrame, and Runner.LocatedAtTheCall for what reads it back. A push
	// after the two assignments below would record the callee as its own
	// caller.
	// The saved list rides on the frame as well as in the local: a frame
	// selection reads `$1`, `$@`, `$*` and `$#` out of the frame it names,
	// and the list of the frame below this one is only knowable here. See
	// Frame.outerParams.
	//
	// The one read of the definition's line, shared by the frame and by the
	// location below: a second `fn.Pos().Line` here would be two spellings
	// of one fact, free to disagree the day a route sets one and not the
	// other.
	//
	// Less whatever a definition seam put in front of the body before
	// parsing it, so that the line named is the line the *file* has: see
	// funcOrigin.wrapperLines, and the offset below, which moves with it.
	origin := r.funcOrigins[fn.Name]
	if inPlace != nil {
		// A body with no name to look up. See inPlaceCall.
		origin = inPlace.origin
	}
	defLine := origin.definitionLine(int(fn.Pos().Line))
	r.pushFrame(Frame{
		// The origin's own file rather than a second lookup of the same
		// field: the two were `r.funcOrigins[name].file` spelled twice, and
		// a call that answers its origin for itself needs them to be one.
		File: origin.file, absFile: origin.absFile, Name: name, Keyword: fn.Keyword,
		FuncLine: defLine, FuncAbsLine: defLine + origin.fileOffset, outerParams: saved,
	})
	// The line the call leaves behind, read from the caller's position as
	// the frame's is. See interp/callerline.go.
	callerLineBack := r.enterCallLine(fn.Keyword)
	// And the arguments, where a debugger has asked for them. After the
	// frame, because the entry records the depth it was taken at. Only a
	// call that pushed pops: a call entered while the record was off is not
	// in it, and one the record was turned on *inside* left an entry that
	// outlives the call. See Runner.pushCallArguments.
	if r.pushCallArguments(args) {
		defer r.popCallArguments()
	}
	if savedIn == "" {
		// The outermost call: what it replaces is the script's own list.
		// See Runner.scriptParamsUnderCalls.
		outer := r.scriptParamsUnderCalls
		r.scriptParamsUnderCalls = saved
		defer func() { r.scriptParamsUnderCalls = outer }()
	}
	r.Params, r.inFunc = args, fn.Name
	// And the namespace the *callee* was written in, which is what makes a
	// namespace lexical rather than dynamic. Measured both ways: a function
	// defined outside and called from inside a body reads the caller's scope,
	// and one defined inside and called from outside still reads the
	// namespace's members. Read off the stored name rather than saved around
	// the call, because a save-and-restore answers the first of those wrong.
	// See interp/namespace.go.
	savedNamespace := r.namespace
	r.namespace = r.namespaceOfFunction(fn.Name)
	// A call is an execution unit, so a bare `exit` or `return` in the body
	// reports what the *body* has run rather than what the caller left
	// behind. Measured: `g() { return; }; false; g` reports 0 in the one
	// column that keeps the register and 1 in the rest. See
	// interp/unitstatus.go.
	leaveTheUnit := r.enterExecutionUnit()
	// Where the loops were when the call was made, for the dialects that do
	// not let a `break` in the body reach them — see Runner.loopControlFloor.
	savedFloor := r.callLoopFloor
	r.callLoopFloor = r.loopDepth
	// And where the tested contexts were, which is the same shape one axis
	// down: `set -e` and the ERR trap inherit a caller's exemption and the
	// implicit return of Semantics.FailureTakesAnImplicitReturn does not.
	// See Runner.callTested for the pair of snippets that part.
	savedCallTested := r.callTested
	r.callTested = r.tested
	// The plain restores, put back by one deferred call rather than seven.
	// Every one of them writes a field and reads none of the others, so their
	// order among themselves changes nothing, and they still unwind after
	// everything entered below them. This function holds more defers than the
	// compiler will open-code, so each one is a runtime call on every function
	// call. Folding seven into one gives back the cost the #7907 split of
	// this function added.
	//
	// The two conditional restores above, the call arguments and the
	// script's parameters, now unwind after these where they used to unwind
	// before. They are independent fields too.
	defer func() {
		r.callTested = savedCallTested
		r.callLoopFloor = savedFloor
		leaveTheUnit()
		r.namespace = savedNamespace
		r.leaveCallLine(callerLineBack)
		r.popFrame()
		r.trapActionOwnBody = savedOwnBody
	}()
	// A function the dialect's prelude defined is the shell speaking rather
	// than the script. See Runner.enterTheSpeaker.
	defer r.leaveTheSpeaker(r.enterTheSpeaker(fn))
	// Where the function was written, so a dialect that numbers a message
	// from the function rather than from the file can subtract it. The frame
	// above carries the same line, for the dialect that reports it per frame
	// rather than only for the one running.
	r.funcLine = defLine
	if numberFrom != nil {
		// A body the shell does not renumber. Only this field moves: the
		// frame pushed above keeps the definition's line, which is what
		// `$funcsourcetrace` reports and what the reference reports there
		// for both spellings alike. See callFuncInPlace.
		r.funcLine = *numberFrom
	}
	// And a line pinned by the *text* the call was written in does not reach
	// the body, whose lines are its own: a trap body reports the line it
	// fired on, and a function it calls reports its own. See
	// Runner.linePinEndsAtACall (#4478).
	if r.linePinEndsAtACall {
		savedPin := r.linePin
		r.linePin, r.linePinEndsAtACall = 0, false
		defer func() { r.linePin, r.linePinEndsAtACall = savedPin, true }()
	}
	// And a line pinned by the *text* the call was written in does not reach
	// the body, whose lines are its own: a trap body reports the line it
	// fired on, and a function it calls reports its own. See
	// Runner.linePinEndsAtACall (#4478).
	// And the body's lines are the body's, whatever offset the *caller* was
	// running under. A command substitution and — in two dialects — `eval`
	// run their text at an offset into the script (Runner.lineBase), and it
	// used to stay in force through a call made from inside one: measured
	// 2026-09-12, `f() { echo $LINENO; }` called as `x=$(f)` on line 4 read
	// 4 here where bash and zsh both say 1. The frame already carries the
	// same idea for the file a body came out of; this is its line half.
	//
	// The body's own offset is not nothing, though, and reading it off the
	// origin rather than writing a zero here is the other half of the same
	// rule. A body read out of `eval`'s text in a dialect that numbers that
	// text on from the caller's lines was numbered at that offset when it
	// was read, and is called after the text has been left — so measured
	// 2026-09-12 over a script file whose line 2 is
	// `eval 'f() { nosuchcmd-xyz; }; f'`, bash 5.3 reports `line 2` where
	// this engine reported `line 1` (#2565). Where the dialect numbers
	// `eval`'s text from one there was no offset in force to record, so the
	// origin holds nothing and this is the zero it always was.
	defer r.leaveABodysNumbering(r.enterABodysNumbering(origin, numberFrom == nil))
	// This call's own serial, because the RETURN trap fires for the one
	// function whose body set it and for nobody else — not a caller, and
	// not a sibling entered after it returned.
	frameSerial := r.currentFrameSerial()
	r.depth++
	defer r.enterACallInAJob(fn)()
	defer r.leaveANoticeScope(r.enterACallsNoticeScope(fn))
	defer r.enterACallInAnElement(fn)()
	// And that a call has been made at all, which the depth cannot say once
	// it comes back down. See Runner.HasEnteredAFunction.
	r.enteredAFunction = true
	// A scope the function's locals unwind into. Opened and closed by the
	// pair above this function, because a call is not the only thing that
	// opens one.
	// See Runner.enterACallsScope.
	sc := r.enterACallsScope(fn.Keyword)
	held, enteredHoldingTheTrap := r.exitTrapOnEntry()
	// And, in the shell where a `function name { … }` call gets a trap table
	// of its own, the rest of that table — taken and emptied here, put back
	// as the call unwinds. EXIT goes with it, which is why this is beside
	// the two records above rather than inside the walk: the value to put
	// back is already on the stack. See localtraps.go.
	r.takeTheTrapTable(sc)
	// And the shell's last command, where this call is it and the dialect
	// runs such a body as the last. See keywordcalltail.go.
	defer r.handTheTailToAKeywordBody(fn)()
	holdsAnExitTrap := r.setTheExitTrapAsideForABody(sc, held, enteredHoldingTheTrap)
	// And, in that same shell, the option table — which the same word
	// scopes and the same word does *not* empty. The body is handed the
	// caller's options live and gives them back at the return, where the
	// trap table above is taken away from it. Beside that one rather than
	// inside the walk over the dialects' hooks for the reason localtraps.go
	// gives about its own store: `set -o` writes the substrate's state, so
	// what puts it back is the substrate's too. See localsetoptions.go.
	r.saveTheOptionTable(sc)
	// And, in that shell again, two of those options are turned off before the
	// body runs — which the save above is what makes safe to do, since the
	// restore at the return is what gives them back. See localsetoptions.go.
	r.suspendWhatAKeywordCallStartsWithout(sc)

	// One dialect fires the DEBUG trap again here: once for the call where
	// it was written, and once more with the frame entered — see
	// Semantics.DebugTrapRefiresOnEnteringAFunction. It goes through the
	// same gating as every other firing, so with the trap kept out of calls
	// there is nothing here to double.
	//
	// The location is the *body's* first line for the duration, which is
	// measured and not an artifact of where this sits: with the definition
	// spread over two lines bash reports the `{` and not the `f()` above it.
	// Put back afterwards, because a body whose commands never run would
	// otherwise leave the line moved.
	enteredAt := r.line
	r.line = int(fn.Body().Pos().Line)
	r.runDebugTrapOnFunctionEntry(ctx)
	r.line = enteredAt

	// A function this shell has been asked to **trace** runs its body with
	// the trace on and gives it back at the return. See
	// Runner.enterAFunctionsTrace.
	defer r.leaveAFunctionsTrace(r.enterAFunctionsTrace(name, fn.Keyword, inPlace != nil))
	// And the body itself is never a head, in any column, however it is
	// written — measured, though the column that writes a head for a `{ }`
	// standing on its own writes none here. See Runner.suppressedHead.
	r.suppressedHead = true
	// And where the reader stands for the duration of the body, which one
	// dialect's `select` refusal reads instead of the clause's own line: a
	// call moves it to the body's **first** line, wherever in the body the
	// refusal happens. The same number the DEBUG trap above is located at,
	// and measured the same way. See Runner.readersLine.
	outerReader := r.readersLine
	r.readersLine = r.lineOf(fn.Body().Pos())
	// And the loop register does not cross a call: measured, a definition
	// inside a function called from a `for` is reported at the definition and
	// not at the loop. See Runner.constructLine.
	outerConstruct := r.constructLine
	r.constructLine = 0
	restoreOpen := r.openRuntimeFresh(fn.Body())
	if inPlace != nil || betweenCommands {
		// A nameless function's body is not a brace group that holds a
		// number of its own: `() { sleep 1 & jobs }` is [1]. See holdsAJobSlot.
		// Nor is the body of one called between commands, which holds
		// nothing either: `precmd() { sleep 1 & }` is [1] where
		// `precmd() { { sleep 1 & } }` is [2]. See Runner.BetweenCommands.
		outerBody := r.bodyHoldsNoSlot
		r.bodyHoldsNoSlot = fn.Body()
		defer func() { r.bodyHoldsNoSlot = outerBody }()
	}
	err := r.command(ctx, fn.Body())
	restoreOpen.undo()
	r.readersLine = outerReader
	r.constructLine = outerConstruct
	// Whatever arrived while the body's *last* command ran, handled before
	// the call unwinds. stmt drains between commands, which leaves the last
	// one of a body with nobody to drain after it: the arrival waited for
	// the caller's next command and the handler then ran outside the
	// function. Measured, and unanimous across the panel — `g() { local
	// v=inner; trap 'echo $v' USR1; kill -USR1 $$; }; v=outer; g` prints
	// inner in bash 3.2, bash 5.3, dash, ksh93 and zsh alike, so it is the
	// core's answer and not an axis.
	//
	// It was invisible until a trap could be *put back* at a return: with
	// the handler unchanged either side of the boundary, running it late
	// only moved the output. With a function-local trap it runs the wrong
	// handler — see localtraps.go.
	r.runPendingTraps(ctx)

	// And the ERR trap, where the dialect judges the body's status in the
	// frame that produced it rather than at the call — see
	// judgeTheBodyForErr. Here, while the frame is still standing, because
	// that is where it was measured: with the action printing `$v` and the
	// body declaring `local v=in`, zsh 5.9.2 writes `in`, so the locals,
	// the positional parameters and the call stack are all still the
	// call's when the handler runs.
	r.judgeTheBodyForErr(ctx)

	// And a fatal signal the shell caught, in the dialect where it ends the
	// call of a `function name { … }` body rather than the shell: here,
	// before the call's own EXIT trap below, which reads what the shell held
	// where the signal landed. The call's status is the signal's, once that
	// trap has run. See keywordcalldeath.go.
	endedBy := r.leaveACallsCounts(fn.Keyword, holdsAnExitTrap)
	caller := callersPlace{params: saved, inFunc: savedIn, funcLine: savedLine, line: calledAt}
	exitTrapReturned := r.leaveACallsScope(ctx, sc, held, enteredHoldingTheTrap, caller)
	r.Params, r.inFunc, r.funcLine = saved, savedIn, savedLine
	r.paramsReplacedBySet = savedReplaced
	return r.finishACall(ctx, fn, name, frameSerial, calledAt, exitTrapReturned, endedBy, err)
}

// finishACall is the last of Runner.callFuncInPlace, once the call's EXIT
// traps have settled and before its deferred restores run: the RETURN trap
// fires, the line goes back to the call, a `return` is consumed, and an error
// or a death that ends at the call is taken. Split out of it (#7907), and
// still run before those restores, because it runs before callFuncInPlace
// returns.
func (r *Runner) finishACall(ctx context.Context, fn *syntax.FuncDecl, name string, frameSerial, calledAt int,
	exitTrapReturned bool, endedBy syscall.Signal, err error,
) error {
	// The RETURN trap, if this call's own body set one. After the locals
	// and parameters are back — the action runs in the caller — and before
	// controlReturn is cleared, so an explicit `return` still fires it.
	//
	// And it is numbered from where it fired, like DEBUG and ERR — see
	// Semantics.CommandTrapBodyLine — which makes *where a return fires* a
	// measurement of its own. It is not the body's last command: measured
	// 2026-09-13 on bash 5.3.15 and bash 3.2, an explicit `return` fires at
	// the `return`'s own line wherever in the body it stands, and a call
	// that falls off the end fires at the line the **body opened** on. The
	// first needs nothing here, because the line record is still sitting on
	// the `return`; the second is this.
	if r.ctl != controlReturn && fn.Body() != nil {
		r.line = r.lineOf(fn.Body().Pos())
	}
	r.runReturnTrap(ctx, frameSerial, name)
	// And the shell is back where the call was made, which is a line the
	// caller's own judging reads: an ERR trap that fires because the *call*
	// failed is located at the call and not at the body's last command.
	// Measured 2026-09-23 with `trap 'echo "ERR:$LINENO"' ERR`, `g() { false;
	// }` on line 2 and `g` on line 3, over a script file:
	//
	//	bash 5.3.20, bash 5.3.15 (glibc)   `ERR:3`
	//	ksh93u+ 2012-08-01                 `ERR:2` and then `ERR:3` — it fires
	//	                                   inside the body as well, and the
	//	                                   second firing is the call's
	//	zsh 5.9.2                          `ERR:0` — that shell numbers a
	//	                                   command trap's body from the body,
	//	                                   so nothing here reaches it
	//
	// So it is the two columns that number a command trap's body from where it
	// fired, and both of them put this firing at the call. We left the line on
	// the body's last command, so bash read 2 for the first and ksh93 read 2
	// twice. The RETURN trap above keeps the body's line, which is its own
	// measured answer and is why this is set after it rather than instead of
	// it (#4173).
	r.line = calledAt
	r.reachedLine = calledAt
	// Whether this call ended on a `return` of its own, which the handler
	// spelled as a `TRAP…` function is judged by — see
	// Runner.forcedByATrapFunction. The last call to unwind writes it, so
	// read straight after a handler's call it is the handler's.
	r.callEndedOnAReturn = r.ctl == controlReturn && !exitTrapReturned
	if r.ctl == controlReturn && !exitTrapReturned {
		// Not a `return` the *trap* wrote. That one belongs to the frame
		// this call is returning into — see runFunctionExitTrap — so it is
		// left standing for the caller to consume, or for the script to end
		// on where there is no caller.
		r.ctl = controlNone
	}
	// One shell ends a fatal error at the call of a keyword-defined body, the
	// way it ends one at an `eval`: the status is the error's and the caller
	// goes on. Asked only once there is an error to catch, so the common path
	// asks nothing. See Semantics.FatalErrorEndsAtAKeywordFunctionCall.
	if fn.Keyword && r.pendingFileError() &&
		r.ask(r.sem().FatalErrorEndsAtAKeywordFunctionCall, "a fatal error ending at the call of a `function` body") {
		r.takeFileError()
	}
	if endedBy != 0 && r.ctl == controlNone {
		// Unless the call's own trap ended the shell or returned from the
		// caller, which keeps what it said.
		r.status, r.diedOfSig = r.signalDeathStatus(endedBy), endedBy
		if endedBy == syscall.SIGINT {
			// And the caller's handler, which is why the call ended: it runs
			// here, reading the call's status, and leaves it standing. See
			// keywordcalldeath.go.
			r.runTheInterruptHandlerACallEndedFor(ctx)
		}
	}
	return err
}

// speakerRecord is who was speaking for the shell, for Runner.leaveTheSpeaker
// to put back.
type speakerRecord struct {
	name        string
	line, depth int
}

// enterTheSpeaker makes a call the shell's speaker where it is the outermost
// call of a function the dialect's prelude defined, and returns who was
// speaking before. Split out of Runner.callFuncInPlace (#7907).
//
// Such a function is the shell speaking rather than the script, so what it
// reports is named after it and located where it was called. The outermost
// such call owns both: a prelude helper it calls in turn adds nothing, because
// the script named the outer one.
func (r *Runner) enterTheSpeaker(fn *syntax.FuncDecl) speakerRecord {
	saved := speakerRecord{r.speaker, r.speakerLine, r.speakerDepth}
	if r.speaker == "" && r.speaksForTheShell(fn) {
		r.speaker, r.speakerLine, r.speakerDepth = fn.Name, r.line, len(r.frames)
	}
	return saved
}

// leaveTheSpeaker puts back who Runner.enterTheSpeaker found speaking.
func (r *Runner) leaveTheSpeaker(saved speakerRecord) {
	r.speaker, r.speakerLine, r.speakerDepth = saved.name, saved.line, saved.depth
}

// bodyNumbering is the numbering Runner.enterABodysNumbering found standing,
// for Runner.leaveABodysNumbering to put back.
type bodyNumbering struct {
	base, offset, origin int
	text                 runningText
}

// enterABodysNumbering moves the line numbering into a call's body, where the
// body is renumbered, and returns what it found. Split out of
// Runner.callFuncInPlace (#7907).
//
// A body that keeps the caller's numbering keeps the **whole** of it, offset
// and text included, so renumber false moves nothing — but what stood is still
// put back. Moving only funcLine left the one call made from inside borrowed
// text answering one line short: `$(() print -r -- $LINENO)` written on line 2
// is 2 on the reference, which is what the substitution itself answers there,
// and was 1 here because the offset the substitution was running under had
// been reset underneath it.
func (r *Runner) enterABodysNumbering(origin funcOrigin, renumber bool) bodyNumbering {
	saved := bodyNumbering{base: r.lineBase, offset: r.fileLineOffset, origin: r.lineOrigin, text: r.runText}
	if renumber {
		r.lineBase = origin.bodyLineBase()
		// And the numbering the body's text had, which a file and the `-c`
		// string do not share. See funcOrigin.bodyLineOrigin.
		r.lineOrigin = origin.bodyLineOrigin(r.lineOrigin)
		r.fileLineOffset = origin.fileOffset
		// And the text the body was read from, on the same terms: a
		// function defined in a sourced file quotes that file however it is
		// called. See runningText.
		r.runText = origin.text
	}
	return saved
}

// leaveABodysNumbering puts back what Runner.enterABodysNumbering found.
func (r *Runner) leaveABodysNumbering(saved bodyNumbering) {
	r.lineBase, r.runText, r.fileLineOffset, r.lineOrigin = saved.base, saved.text, saved.offset, saved.origin
}

// leaveACallsCounts takes a returning call out of the counts it entered, and
// answers the fatal signal that ends a keyword call rather than the shell, or
// zero. Split out of Runner.callFuncInPlace (#7907).
func (r *Runner) leaveACallsCounts(keyword, holdsAnExitTrap bool) syscall.Signal {
	if holdsAnExitTrap {
		r.exitTrapsHeldByCalls--
	}
	if !keyword {
		return 0
	}
	r.keywordCalls--
	return r.endTheCallOnADeath(r.depth)
}

// enterACallsScope opens the scope a call's locals unwind into and puts aside,
// inside it, what the body must not see or must give back. Split out of
// Runner.callFuncInPlace (#7907).
func (r *Runner) enterACallsScope(keyword bool) *scope {
	sc := r.pushScope(keyword)
	if keyword {
		// Counted for the front end's watch, which hands a death from
		// outside over where one of these would end on it. See
		// keywordcalldeath.go.
		r.keywordCalls++
	}
	// The frame now knows where its own scope sits, which is what a frame
	// selection needs to read the locals standing in it. Here rather than at
	// the push, because the frame goes on the stack before the scope does
	// and the window starts above the call's own. See Frame.scopeBase.
	r.markFrameScopeBase()
	// And a `getopts` cursor of its own, where the dialect gives a function
	// one. A function that parses options is only callable twice if the
	// second call starts over, which is why one shell's own function library
	// is written without the `local OPTIND=1` the others need.
	r.localizeGetoptsCursor(sc)
	// And, in the dialect whose bodies read past them, the declarations the
	// calls below this one made — put aside for the duration. Here rather
	// than at the first read, because the seal is over the shell's one table
	// of names and a body that never reads `v` may still write it. See
	// staticscope.go.
	r.sealCallerLocals(sc)
	// And the export the cells an enclosing call's prefix made carry, which
	// such a body does not hand its own children. See
	// Runner.sealEnclosingPrefixExports.
	r.sealEnclosingPrefixExports(sc)
	// And, in the dialect with a second declaration word, the names the
	// calls below this one declared **private** — put aside for exactly the
	// same reason and through the same machinery, over a set of names
	// instead of over all of them. Here rather than at the first read
	// because the boundary is the *frame*: a body that never mentions the
	// name may still write it, and a subshell or a command substitution
	// inside the declaring call is not a frame and sees it. See
	// interp/privatescope.go, where the measured table is.
	r.sealPrivateNames(sc)
	// And whatever a dialect saves around every call, taken now rather than
	// when the body asks for it: the option table, in the shell whose
	// options are function-scoped. See AtEveryFunctionCall for why the
	// moment has to be this one and why the runner is handed in.
	for _, save := range r.aroundFunctionCalls {
		if restore := save(r); restore != nil {
			sc.onReturn = append(sc.onReturn, restore)
		}
	}
	return sc
}

// functionTrace is what Runner.enterAFunctionsTrace found standing, for
// Runner.leaveAFunctionsTrace to put back.
type functionTrace struct {
	wasMarked    bool
	boundOutside bool
	// restore is whether the xtrace option goes back at the return, and
	// wasTracing what it goes back to.
	restore    bool
	wasTracing bool
}

// enterAFunctionsTrace sets the trace for a call's body and returns what it
// found, for Runner.leaveAFunctionsTrace. Split out of Runner.callFuncInPlace
// (#7907); the three restores that were deferred one by one there are one
// deferred call now, made in the same order.
//
// A function this shell has been asked to **trace** runs its body with the
// trace on and gives it back at the return, whatever the caller had. See
// Runner.SetTracedFunctions, and note that this is a property of the call
// rather than of the option: a function the mark is on traces wherever it is
// called from, and the function it calls in turn does not.
func (r *Runner) enterAFunctionsTrace(name string, keyword, nameless bool) functionTrace {
	// Set for **every** call and not only for a marked one, which is what
	// makes the mark stop at the body it is on: entering an unmarked
	// function clears it, so the function a traced one calls is traced only
	// in the caller's line that calls it.
	t := functionTrace{wasMarked: r.xtraceByMark}
	r.xtraceByMark = r.tracesFunction(name, keyword)
	// And the *other* trace mark, which is a different shell's and behaves
	// the other way round: it turns the real `xtrace` option on rather than
	// carrying a flag beside it, and what a marked body calls is traced too
	// unless the letter says otherwise. See interp/functiontrace.go, and
	// Runner.funcTraceMarks for why the two tables are not one.
	//
	// The option is saved and put back for **every** call in the column that
	// restores it, marked or not — that is the general rule the mark leans
	// on, and it is why `set +x` inside a traced body does not outlive the
	// call. A column that does not restore only saves where this call is
	// about to change the option, so an ordinary `f() { set -x }` goes on
	// leaving the trace on there.
	mode := r.functionTraceMarkMode(name)
	t.boundOutside = r.xtraceBoundToTheBody
	// A nameless function is part of the body it is written in, so it
	// carries that body's mark rather than being the first body past it.
	// Measured 2026-10-01 on zsh 5.9.2: with `fn() { () { gn; () { true } }
	// }` and `functions -T fn`, both nameless bodies trace and gn's does
	// not — the call line `+(anon):0> gn` is written and nothing under it.
	// It still restores the option on the way out: `() { set -x }; print
	// after` traces nothing after.
	inheritsTheMark := nameless && mode == functionTraceUnmarked
	if inheritsTheMark {
		mode = functionTraceUnmarked
		if t.boundOutside {
			mode = functionTraceBodyAlone
		}
	}
	if r.functionCallRestoresTheTrace() || mode != functionTraceUnmarked || t.boundOutside {
		t.restore, t.wasTracing = true, r.xtrace
	}
	switch {
	case inheritsTheMark:
		// Neither on nor off: the trace is whatever the body around it had.
	case mode != functionTraceUnmarked:
		r.xtrace = true
		r.MarkOptionsMoved()
	case t.boundOutside:
		// The caller's mark said its trace stops at its own body, and this
		// is the body it stops before. A name holding a mark of its own
		// never gets here, which is measured: `-T f` calling `g` calling a
		// `-t h` traces h.
		r.xtrace = false
		r.MarkOptionsMoved()
	}
	r.xtraceBoundToTheBody = mode == functionTraceBodyAlone
	return t
}

// leaveAFunctionsTrace puts back what Runner.enterAFunctionsTrace found, in
// the reverse of the order it was taken.
func (r *Runner) leaveAFunctionsTrace(t functionTrace) {
	r.xtraceBoundToTheBody = t.boundOutside
	if t.restore && r.xtrace != t.wasTracing {
		r.xtrace = t.wasTracing
		r.MarkOptionsMoved()
	}
	r.xtraceByMark = t.wasMarked
}

// exitTrapOnEntry records the EXIT trap a call is entered under, and answers
// whether the call holds it. Split out of Runner.callFuncInPlace (#7907).
//
// What the EXIT trap was on the way in, so zsh can tell whether this function
// set one of its own — and the answer the axis gave when that inherited trap
// was set, which goes back with it. And the function the EXIT handler is
// spelled as, which is part of the same slot: see restoreTheExitTrapFunction.
func (r *Runner) exitTrapOnEntry() (heldExitTrap, bool) {
	outerTrapFn := r.trapFuncs["EXIT"]
	held := heldExitTrap{r.exitTrap, r.trapDepth, r.exitTrapLocal, outerTrapFn, r.funcs[outerTrapFn]}
	// And whether the scoping was on at the *entry*, which is a second
	// moment and a second question: it decides whether this call holds the
	// trap it inherited, where Semantics.ExitTrapIsFunctionLocal read at the
	// `trap` command decides whether the call's own trap fires here. The two
	// come apart, and measured on zsh 5.9.2 (`-f`, 2026-09-25) they come
	// apart in both directions — see the branches at the return.
	enteredHoldingTheTrap := r.sem().ExitTrapIsFunctionLocal == Yes
	// Except for the call the EXIT trap is firing, which is the handler
	// itself running at the exit and holds nothing from itself: measured
	// 2026-10-02 on zsh 5.9.2, `TRAPEXIT() { print E; functions TRAPEXIT
	// >/dev/null; print f=$? }; TRAPEXIT` writes f=1 for the call the
	// script makes and f=0 for the one the exit makes, and a `trap` in the
	// second lists the function.
	firing := r.inExitTrap && held.trap == nil && outerTrapFn != ""
	return held, enteredHoldingTheTrap && !firing
}

// setTheExitTrapAsideForABody empties the EXIT slot for the length of a body,
// where the call took a trap table of its own or holds the caller's trap, and
// answers whether the call is holding the shell's EXIT trap off to one side.
// Split out of Runner.callFuncInPlace (#7907).
//
// The answer is what the shell still runs at its end if a death goes on past
// the call. See Runner.exitTrapsHeldByCalls.
func (r *Runner) setTheExitTrapAsideForABody(sc *scope, held heldExitTrap, enteredHoldingTheTrap bool) bool {
	holdsAnExitTrap := sc.trapTableWasTaken && held.trap != nil
	if holdsAnExitTrap {
		r.exitTrapsHeldByCalls++
	}
	if sc.trapTableWasTaken {
		r.exitTrap, r.trapDepth, r.exitTrapLocal = nil, 0, Unspecified
	} else if enteredHoldingTheTrap && (held.trap != nil || held.fn != "") {
		// Held, the caller's handler is not this call's at all: it is set
		// aside for the length of the body and comes back at the return,
		// whatever the body did to EXIT. Measured 2026-10-02 on zsh 5.9.2:
		// `fn1() { trap 'print EXIT1' EXIT; fn2() { trap - EXIT }; fn2 };
		// fn1` writes EXIT1, and with fn1's handler spelled `TRAPEXIT`,
		// fn2's `unfunction TRAPEXIT` is `no such hash table element` —
		// the function is not there to remove (#5147).
		r.exitTrap, r.trapDepth = nil, 0
		if held.fn != "" {
			delete(r.trapFuncs, "EXIT")
			r.dropFunc(held.fn)
		}
	}
	return holdsAnExitTrap
}

// leaveACallsScope closes the scope Runner.enterACallsScope opened, firing
// and settling the EXIT traps on either side of it, and reports whether a trap
// that fired returned. Split out of Runner.callFuncInPlace (#7907).
func (r *Runner) leaveACallsScope(ctx context.Context, sc *scope, held heldExitTrap, enteredHoldingTheTrap bool,
	caller callersPlace,
) bool {
	// The call's own EXIT trap, where what is leaving the call is a stop that
	// ends the shell from inside it. See Runner.fireAStoppedCallsExitTrap.
	exitTrapReturned := r.fireAStoppedCallsExitTrap(ctx, sc, held, enteredHoldingTheTrap)
	r.depth--
	r.popScope(sc)
	// The last thing read off the scope, so it goes back for the next call
	// once that is read. See scopespares.go.
	tableTaken := sc.trapTableWasTaken
	r.spares.releaseScope(sc)
	// zsh runs an EXIT trap set *inside* a function when the function
	// returns, and ksh93 runs the one a call's own table holds. See
	// Runner.returnTheExitTraps.
	return r.returnTheExitTraps(ctx, held, enteredHoldingTheTrap, tableTaken, caller, exitTrapReturned)
}

// fireAStoppedCallsExitTrap runs the call's own EXIT trap where what is
// leaving the call is a stop that ends the shell from inside it, and reports
// whether the trap returned. Split out of Runner.callFuncInPlace (#7907).
//
// Fired while the frame still stands, so it reads the call's locals,
// parameters and stack as the stop left them. The stop decides, and not the
// trap: an ordinary return fires the same trap in the caller, in
// Runner.returnTheExitTraps. Measured 2026-12-26 on zsh 5.9.3 under `-f -c`,
// `f() { local x=in; trap 'echo "x=$x a=$1 ft=$funcstack"' EXIT; STOP; };
// x=out; set -- top; f arg`:
//
//	false under set -e, : ${q?b}, kill -HUP $$   x=in a=arg ft=f
//	the same body with no STOP, or exit 3        x=out a=top ft=
//
// It is the set Runner.heldExitTrapIsLost answers for, which holds whether or
// not the caller had a trap for the call to hold: the rows above have none.
// Spelled as `TRAPEXIT` it is the same. ksh93u+'s `function` scope fires its
// trap in the caller for every one of these, and that shell takes a table of
// its own rather than holding the trap, so it never reaches here (#7148).
func (r *Runner) fireAStoppedCallsExitTrap(ctx context.Context, sc *scope, held heldExitTrap,
	enteredHoldingTheTrap bool,
) bool {
	if !enteredHoldingTheTrap || sc.trapTableWasTaken || !r.heldExitTrapIsLost() ||
		r.exitTrap == nil || r.exitTrap == held.trap || r.trapDepth != r.depth ||
		!r.ask(r.exitTrapLocal, "an EXIT trap set in a function firing when it returns") {
		return false
	}
	// Nothing comes back under it: the held trap, if there was one, is lost
	// below with the slot empty.
	body := *r.exitTrap
	r.exitTrap, r.trapDepth, r.exitTrapLocal = nil, 0, Unspecified
	returned := r.runFunctionExitTrap(ctx, body)
	r.restoreTheExitTrapFunction("", nil)
	return returned
}

// callersPlace is what a call returns its caller to: the parameters, the
// function and its line, and the line the call was made on.
type callersPlace struct {
	params   []string
	inFunc   string
	funcLine int
	line     int
}

// fireExitTrapInTheCaller runs an EXIT trap a call set, with the call already
// left: in the caller's frame, with the caller's parameters, at the line of
// the call. Measured 2026-10-16, and the two columns that fire a
// function-local EXIT trap agree — `f(){ local v=in; trap 'echo v=$v a=$1
// ft=$funcstack' EXIT; }; v=out; set -- top; f arg` is `v=out a=top ft=` on
// zsh 5.9.2, and the `function f` spelling is `v=out a=top` on ksh93u+. Where
// it fired is the call's line too: a body line after it is the caller's line
// plus the body's in ksh93 (`t.sh: line 10:` for a call on line 9, with no
// `f:` frame) and the call's line in zsh (`z2.sh:9:`). This ran it inside the
// frame, so it read the function's `$1`, its stack, and the body's last line
// (#6720).
func (r *Runner) fireExitTrapInTheCaller(ctx context.Context, body string, caller callersPlace) bool {
	params, inFunc, funcLine, line := r.Params, r.inFunc, r.funcLine, r.line
	r.Params, r.inFunc, r.funcLine, r.line = caller.params, caller.inFunc, caller.funcLine, caller.line
	var top Frame
	popped := len(r.frames) > 0
	if popped {
		top = r.frames[len(r.frames)-1]
		r.frames = r.frames[:len(r.frames)-1]
	}
	defer func() {
		if popped {
			r.frames = append(r.frames, top)
		}
		r.Params, r.inFunc, r.funcLine, r.line = params, inFunc, funcLine, line
	}()
	return r.runFunctionExitTrap(ctx, body)
}

// returnTheExitTraps settles the EXIT slot as a call returns: the call's own
// trap fires or stands, and the trap it held comes back or is lost. It answers
// whether a trap that fired returned, and passes returned through where none
// fired. Split out of Runner.callFuncInPlace (#7907).
//
// zsh runs an EXIT trap set *inside* a function when the function returns,
// and then forgets it; the other three keep it for the end of the script.
// Only a trap this call installed counts, which is what the depth records —
// an inherited one is the caller's business.
func (r *Runner) returnTheExitTraps(ctx context.Context, held heldExitTrap, enteredHoldingTheTrap, tableTaken bool,
	caller callersPlace, returned bool,
) bool {
	// Whether the trap this call is holding goes back at all. A stop that
	// ends the shell from inside the call leaves it where it was set aside,
	// so the shell ends without it; only the call's own trap still fires on
	// the way out. See Runner.heldExitTrapIsLost, and
	// Semantics.StopInsideACallLosesTheHeldExitTrap for the panel (#6952,
	// #7007).
	losing := enteredHoldingTheTrap && (held.trap != nil || held.fn != "") && r.heldExitTrapIsLost()
	switch {
	case tableTaken:
		// The call had a table of its own, so anything standing under EXIT
		// now is this call's: it fires here, and the caller's comes back
		// whether or not there was one to fire — unless the shell ended
		// inside this table, which the caller's never comes back to. See
		// keywordcalltail.go.
		body := r.exitTrap
		r.exitTrap, r.trapDepth, r.exitTrapLocal = held.trap, held.depth, held.local
		if r.endedInsideACallsTable {
			r.exitTrap, r.trapDepth, r.exitTrapLocal = nil, 0, Unspecified
		}
		if body != nil {
			returned = r.fireExitTrapInTheCaller(ctx, *body, caller)
		}
		r.restoreTheExitTrapFunction(held.fn, held.decl)
	case r.exitTrap != nil && r.exitTrap != held.trap && r.trapDepth == r.depth+1:
		returned = r.returnACallsOwnExitTrap(ctx, held, enteredHoldingTheTrap, losing, caller, returned)
	case enteredHoldingTheTrap && r.exitTrap == nil && (held.trap != nil || held.fn != ""):
		// The body set nothing, or took away what it had: the handler set
		// aside at the entry comes back. See the entry.
		if losing {
			r.loseTheHeldExitTrap(held)
		} else {
			r.exitTrap, r.trapDepth, r.exitTrapLocal = held.trap, held.depth, held.local
			r.restoreTheExitTrapFunction(held.fn, held.decl)
		}
	}
	return returned
}

// returnACallsOwnExitTrap is Runner.returnTheExitTraps for a call that set an
// EXIT trap of its own. Whether it fires here is the answer the axis gave when
// the `trap` command ran — recorded then rather than asked now, because one
// dialect spells the axis as an option a body can move after setting the trap
// and the two moments disagree. See Runner.exitTrapLocal for the pair that
// separates them.
func (r *Runner) returnACallsOwnExitTrap(ctx context.Context, held heldExitTrap, enteredHoldingTheTrap, losing bool,
	caller callersPlace, returned bool,
) bool {
	switch {
	case r.ask(r.exitTrapLocal, "an EXIT trap set in a function firing when it returns"):
		body := *r.exitTrap
		if losing {
			// The call's own fires and nothing comes back under it:
			// measured, `f() { trap 'echo FT' EXIT; false; }` under
			// `set -e` writes FT and not the caller's T.
			r.exitTrap, r.trapDepth, r.exitTrapLocal = nil, 0, Unspecified
			returned = r.fireExitTrapInTheCaller(ctx, body, caller)
			r.restoreTheExitTrapFunction("", nil)
			r.loseTheHeldExitTrap(held)
		} else {
			r.exitTrap, r.trapDepth, r.exitTrapLocal = held.trap, held.depth, held.local
			returned = r.fireExitTrapInTheCaller(ctx, body, caller)
			r.restoreTheExitTrapFunction(held.fn, held.decl)
		}
	case losing:
		// It does not fire here, and the held trap does not come back
		// over it either, so the body's stands and fires at the end:
		// measured, `f() { setopt posixtraps; trap 'echo F' EXIT;
		// false; }` under `set -e` writes F where T was set at the top.
		r.loseTheHeldExitTrap(held)
	case enteredHoldingTheTrap && held.trap != nil:
		// It does not fire, and the call was nonetheless entered with
		// the scoping on — so the trap it inherited was held for it and
		// comes back now, over the top of the one the body set.
		//
		// Measured on zsh 5.9.2 (`-f`, 2026-09-25) with a `print
		// TOP-EXIT` trap at the top level: `f() { setopt posixtraps;
		// trap 'print F-EXIT' EXIT }` leaves `trap` listing TOP-EXIT
		// after the call and writes TOP-EXIT at exit, while the same
		// body with the `setopt` moved *above* the call leaves F-EXIT
		// listed and writes F-EXIT. Only the state at the entry differs.
		//
		// The inherited trap has to be there to come back: with no
		// top-level trap the same body leaves its own F-EXIT installed
		// and fires it at the shell's exit, which is why this is not a
		// plain restore. And a shell that never holds the trap — the
		// other four dialects, where the axis is No — never reaches
		// here, so a function's EXIT trap replaces the caller's there
		// as it always has.
		r.exitTrap, r.trapDepth, r.exitTrapLocal = held.trap, held.depth, held.local
		r.restoreTheExitTrapFunction(held.fn, held.decl)
	}
	return returned
}

// functionExitTrapSkippedByAGiveUp reports whether the call is being left by
// an error the shell reported and gave up over, in the dialect that does not
// run a function-local EXIT trap for one. See
// Semantics.FunctionExitTrapSkippedByAGiveUp for the rows (#6667).
//
// The kinds are the ones a `-c` string's own EXIT trap is skipped for —
// Runner.exitTrapSkippedOnACommandString — and for the same reason
// `${x?word}` is not among them: it is a stop the script asked for, and the
// handler runs. An `exit` and errexit are requests too, and the kind is left
// standing by both, so they are excluded by what raised the stop rather than
// by the kind.
//
// Read rather than asked: the two columns that fire a function-local EXIT
// trap at all both answer it, and the others never reach here.
func (r *Runner) functionExitTrapSkippedByAGiveUp(ctl control) bool {
	if ctl != controlExit || r.exitRan || r.errexitStopped {
		return false
	}
	switch r.abandon {
	case abandonError, abandonUsage, abandonSubstParse:
	default:
		return false
	}
	return r.sem().FunctionExitTrapSkippedByAGiveUp == Yes
}

// exitTrapAfterAGiveUp reports whether an EXIT trap is running because the
// shell gave up over an error it reported, as against the script running out,
// an `exit`, or errexit firing. `${x?word}` counts: it is a stop the script
// asked for as far as skipping the trap goes, and an error as far as the
// status the trap reads goes — see Semantics.ExitTrapAfterAGiveUpSeesEarlierStatus.
func (r *Runner) exitTrapAfterAGiveUp(ctl control) bool {
	if ctl != controlExit || r.exitRan || r.errexitStopped {
		return false
	}
	switch r.abandon {
	case abandonError, abandonUsage, abandonSubstParse, abandonParamError:
		return true
	}
	return false
}

// runFunctionExitTrap runs an EXIT trap at the return of the call that set
// it, in the two shells that fire one there — zsh by a rule of its own, and
// ksh93 because a `function name { … }` call has a trap table of its own and
// this is where it is given back.
//
// The status the call is returning with is what the trap body reads as `$?`
// and what the call hands back afterwards. It is the reason the construct
// exists: `f() { trap cleanup EXIT; …; return 1 }` is written so that `f ||
// die` still works, and a cleanup that reports its own result instead makes
// every call look like a success — silently, since a branch not taken prints
// nothing.
//
// Measured 2026-09-15 on zsh 5.9.2 over a script file: `g() { trap ':' EXIT;
// return 2; }; g` is 2, `h() { trap 'false' EXIT; return 0; }; h` is 0, and a
// body reading `$?` sees the call's status rather than the trap's. So the
// trap's own result is discarded in both directions, which is what makes this
// a restore rather than a "keep the worse of the two".
//
// # A `return` written in the body
//
// The second result says the body ended on one, and it is the caller's rather
// than this call's: the frame whose trap it is has already been left by the
// time the handler runs, so the `return` acts on the frame the shell is
// returning *into*. Measured 2026-09-18 over script files under `env -i`, in
// both columns that fire a function-local EXIT trap at all:
//
//	p() { trap 'return 9' EXIT; return 3; }; p; printf 'after'
//	    zsh 5.9.2: nothing, exit 9      ksh93u+ (`function p`): the same
//	q() { p; printf 'in q'; }; q; printf 'after -> %s' "$?"
//	    both: `after -> 9`, with `in q` never printed
//	r() { q; printf 'in r'; }; r; printf 'after'
//	    both: `in r` and `after`, with `in q` never printed
//
// so it is exactly one frame and not "the shell": with a caller, the caller
// returns and its own caller carries on; with none, the script ends. A
// subshell is the same boundary — `( p; printf 'in sub' )` prints nothing.
//
// Unanimous rather than an axis. bash and dash never fire a function-local
// EXIT trap, so the question cannot be put to them at all, and the two
// columns that can be asked agree — which makes it the core's answer. This
// shell consumed the `return` as the call's own, so the script carried on
// into the next line at the status the trap named (#2990).
//
// `exit` in the same body needs none of this and never did: it ends the
// script wherever it is written, which is what controlExit already means.
func (r *Runner) runFunctionExitTrap(ctx context.Context, body string) (returnedFromTheCaller bool) {
	ctl := r.ctl
	if r.functionExitTrapSkippedByAGiveUp(ctl) {
		return false
	}
	if r.exitTrapSkippedByADeath() {
		// A death the shell sent itself, unwinding the call on its way out,
		// runs the call's own trap no more than the shell's. Measured
		// 2026-11-01 on zsh 5.9.2 under `-f -c`, each shell in a session of
		// its own: `f() { trap 'echo local' EXIT; kill -TERM $$; }; f` and
		// the same from a `(kill -TERM $$)` in the body write nothing and
		// die of TERM, with or without a top-level trap, and so does a
		// caller's trap over a call that sent it; HUP, an exit there, writes
		// `local`. And in ksh93u+ `function f { trap 'echo local' EXIT; kill
		// -SEGV $$; }; f` writes nothing, the SEGV ending the shell where it
		// lands (#7149). A death a `function` call ends is no longer one here.
		return false
	}
	r.ctl = controlNone
	returned := r.status
	if r.exitTrapAfterAGiveUp(ctl) &&
		r.ask(r.sem().ExitTrapAfterAGiveUpSeesEarlierStatus, "the `$?` an EXIT trap reads after a fatal error") {
		// Read by the handler alone; the caller still gets the error's
		// status, put back below. See
		// Semantics.ExitTrapAfterAGiveUpSeesEarlierStatus (#6873).
		r.status = r.statusWhenTheCommandBegan
	}
	if ctl == controlExit && r.exitRan &&
		r.sem().FunctionExitTrapReadsZeroOnAnExit == Yes {
		// Read as 0 by the handler, and only by the handler: the shell still
		// leaves with the status the `exit` named, which is put back below.
		// See Semantics.FunctionExitTrapReadsZeroOnAnExit (#6836).
		r.status = 0
	}
	r.runTrapBody(ctx, "EXIT", body)
	if r.ctl == controlReturn {
		return true
	}
	if r.ctl == controlNone {
		r.ctl = ctl
		// Only where the body ran to its end. A body that says `exit 4` or
		// `return 9` is naming a status outright, and that one is the
		// shell's — measured, `f() { trap 'exit 4' EXIT; return 3; }; f`
		// ends the script at 4.
		r.status = returned
	}
	return false
}
