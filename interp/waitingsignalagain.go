// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"
	"syscall"
)

// A signal that arrives again while it is already waiting — after it arrived
// and before its handler had a turn (#7166).
//
// The rule has one noun in it, and the noun is *waiting*: not the number of
// signals sent, not the one `kill` that sent them, and not where they came
// from. Measured 2026-11-01 under `-c`, each shell in a process group of its
// own (`perl -e 'setpgrp(0,0); exec @ARGV'`), `trap "echo T" USR1` in front
// of each row:
//
//	                                                bash 5.3.20, 3.2.57,
//	                                                ksh93u+, dash, ash    zsh 5.9.2
//	kill -USR1 $$ $$; echo after                    T after               T T after
//	kill -USR1 0 $$; echo after                     T after               T T after
//	kill -USR1 0; kill -USR1 0; echo after          T T after             T T after
//	two /bin/kill -USR1 $$, 0.2 s apart, from a
//	  background job, during one /bin/sleep 1       T after               T T after
//	the same, the second during a second /bin/sleep T T after             T T after
//
// The last two rows are the pair that holds the sender fixed: the same
// external program, the same signal, the same two sends — and what moves the
// answer is only whether the shell had a turn to run the handler between
// them. And the first row against the fourth holds the arrival fixed while
// changing the sender from one builtin to two processes, which moves nothing.
// The second row is the first since #7163, which answers the shell's own copy
// of a group kill at the send. BusyBox ash is 1.38.0 in `busybox:latest`.
//
// Two different signals waiting both run, in every column. USR1, USR2 and
// USR1 again, sent by `/bin/kill` during one `/bin/sleep`, run `U1 U2` in
// bash, dash and ash and `U2 U1` in ksh93 — the order is
// Semantics.WaitingHandlersRun — and `U1 U2 U1` in zsh. With a turn between
// them, as `kill -USR1 $$; kill -USR2 $$ $$ $$; kill -USR1 $$ $$ $$` gives,
// they are `U1 U2 U1` in the five, and zsh runs all seven.
//
// A forked body answers as the shell does: `( trap "echo T" USR1; kill -USR1
// <own pid> <own pid>; echo after )` is `T after` in bash 5.3 with
// `$BASHPID`, and `T T after` in zsh with `$sysparams[pid]`.
//
// **A child's state change is a question of its own**, because the columns
// that fold a repeated signal do not all fold it. CHLD is raised here once per
// child the shell reaped (Runner.childReaped). Measured 2026-12-25 under `-c`,
// each shell in a process group of its own, `trap "echo C" CHLD` in front of
// each row (#7242):
//
//	                                       dash, BusyBox ash 1.37.0   bash 5.3.20
//	/usr/bin/true | /usr/bin/true          C after                    C C after
//	/bin/sleep 0.1 & /bin/sleep 0.3 &
//	  /bin/sleep 0.6; echo after           C after                    C C C after
//	/bin/sleep 0.1 & /bin/sleep 0.6 &
//	  /bin/sleep 0.3; echo mid;
//	  /bin/sleep 0.5; echo after           C mid C after              C C mid C C after
//	/bin/sleep 0.1; /bin/sleep 0.1         C C after                  C C after
//
// The last row is the turn between them, which makes the two children two
// everywhere; the first is the pair that holds the children fixed and lets
// only the waiting decide. ksh93u+ and zsh 5.9.2 count no foreground child
// (Semantics.ChildConditionCountsEveryReapedChild) and run one CHLD per
// background child that ended while one foreground command ran: `C C` for
// the second row, `C C C` for three children during `wait`. So
// WaitingSignalArrivingAgainRunsOnce reads the other conditions and
// Semantics.WaitingChildConditionArrivingAgainRunsOnce reads this one.
//
// What dash and ash do with a `wait` that a child ends during is a different
// rule again: their `wait` comes back on the trapped CHLD, so the children
// still running wait for the next turn rather than folding into this one.
// That is Semantics.ChildConditionEndsAWait, read by
// Runner.childConditionEndsThisWait below (#7714).

// waitingSignalAgainAxis names the axis in a refusal.
const waitingSignalAgainAxis = "how often a signal that arrived again while it was waiting runs its handler"

// waitingChildAgainAxis names the axis in a refusal.
const waitingChildAgainAxis = "how often `CHLD` runs its handler for several children that ended while it was waiting"

// turnsTaken is the conditions of one batch whose handler has had its turn,
// where the dialect runs a condition waiting more than once a single time:
// signals says so of every condition but a child's state change, and child
// of that one. A nil one runs every arrival.
type turnsTaken struct {
	signals, child bool
	taken          map[string]bool
}

// again reports whether an arrival repeats one that already had its turn in
// this batch, and records that this one has.
func (t *turnsTaken) again(name string) bool {
	if t == nil {
		return false
	}
	once := t.signals
	if name == "CHLD" {
		once = t.child
	}
	if !once {
		return false
	}
	if t.taken[name] {
		return true
	}
	if t.taken == nil {
		t.taken = map[string]bool{}
	}
	t.taken[name] = true
	return false
}

// arrivingAgainRunsOnce reads Semantics.WaitingSignalArrivingAgainRunsOnce
// and Semantics.WaitingChildConditionArrivingAgainRunsOnce for one batch of
// waiting arrivals, and answers what to skip: a turnsTaken where the arrivals
// of a condition in it more than once run its handler once, nil where every
// arrival runs. handled reports whether a condition has a handler that runs
// something.
//
// Each axis is asked only where the batch holds a condition it is about with
// a handler twice, the one place its answers part. The bool is false where an
// axis asked has no answer, and nothing is then run.
func (r *Runner) arrivingAgainRunsOnce(batch []string, handled func(string) bool) (*turnsTaken, bool) {
	signals, child := repeatsAHandledSignal(batch, handled)
	var t turnsTaken
	if signals {
		switch a := r.sem().WaitingSignalArrivingAgainRunsOnce; a {
		case Yes:
			t.signals = true
		case No:
		default:
			r.ask(a, waitingSignalAgainAxis)
			return nil, false
		}
	}
	if child {
		switch a := r.sem().WaitingChildConditionArrivingAgainRunsOnce; a {
		case Yes:
			t.child = true
		case No:
		default:
			r.ask(a, waitingChildAgainAxis)
			return nil, false
		}
	}
	if !t.signals && !t.child {
		return nil, true
	}
	return &t, true
}

// repeatsAHandledSignal reports whether a batch holds one condition with a
// handler more than once: signals for any condition but a child's state
// change, and child for that one.
func repeatsAHandledSignal(batch []string, handled func(string) bool) (signals, child bool) {
	for i, name := range batch {
		if !slices.Contains(batch[i+1:], name) || !handled(name) {
			continue
		}
		if name == "CHLD" {
			child = true
		} else {
			signals = true
		}
	}
	return signals, child
}

// childConditionEndsAWaitAxis names Semantics.ChildConditionEndsAWait in a
// refusal.
const childConditionEndsAWaitAxis = "whether a trapped `CHLD` that arrives during a `wait` ends it"

// pendingTrapForAJobWait is the question a `wait` on j asks each time
// something may have arrived: pendingTrap, which never ends one on a child's
// state change, and then Runner.childConditionEndsThisWait, which ends it on
// one in the dialects whose `wait` comes back for it.
func (r *Runner) pendingTrapForAJobWait(j *Job) func() (syscall.Signal, bool) {
	return func() (syscall.Signal, bool) {
		if sig, ok := r.pendingTrap(); ok {
			return sig, true
		}
		return r.childConditionEndsThisWait(j)
	}
}

// childConditionEndsThisWait reports whether a handled `CHLD` waiting to run
// ends a `wait` on j, with the signal it reports — 128 plus SIGCHLD's own
// number, 148 on darwin and 145 on linux. See
// Semantics.ChildConditionEndsAWait for the measurements (#7714).
//
// Asked only where a handled `CHLD` is waiting while the wait is on, which is
// the one place the answers part. Unanswered, it is refused by name and the
// wait ends with nothing to report; the caller sees r.unspecified.
func (r *Runner) childConditionEndsThisWait(j *Job) (syscall.Signal, bool) {
	if !r.handledChildConditionWaiting() {
		return 0, false
	}
	switch a := r.sem().ChildConditionEndsAWait; a {
	case ChildConditionNeverEndsAWait:
		return 0, false
	case ChildConditionEndsAWaitForAJobStillRunning:
		// The job's own ending is recorded a moment before the close that
		// releases this wait, so a `CHLD` seen with the job already ending
		// is the job's own, and the job's status is the answer.
		if j.ending.Load() {
			return 0, false
		}
	case ChildConditionAlwaysEndsAWait:
	default:
		r.ask(Unspecified, childConditionEndsAWaitAxis)
		return 0, true
	}
	return trapConditionSignal("CHLD"), true
}

// handledChildConditionWaiting reports whether a `CHLD` with a handler that
// runs something is among the arrivals waiting to run.
func (r *Runner) handledChildConditionWaiting() bool {
	s := r.signals
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drainForwarded()
	if body, ok := s.traps["CHLD"]; !ok || body == "" {
		return false
	}
	return slices.Contains(s.pending, "CHLD")
}
