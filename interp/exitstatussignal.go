// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strconv"
	"syscall"

	"github.com/blairham/sh/syntax"
)

// recordExitStatusDeath notes, for an `exit` given n, the signal the shell
// ends by instead of a status, in the dialect that reads 256 + N on the way
// out as a death by signal N. See Semantics.ExitPastTheByteDiesBySignal.
//
// Only a signal whose default ends the process: ksh93u+ hangs on 256 + N for
// one that does not — URG, CONT, CHLD, WINCH and INFO, measured 2026-12-01 —
// and suspends itself on a stopping one, and neither is a way out this shell
// imitates, so those leave with the masked status every other shell has.
// Each `exit` with an operand decides afresh, so an EXIT trap's `exit 0`
// after `exit 271` leaves 0.
//
// The operand is read again as written: the status the builtin settled on
// has already lost the high bits in that dialect, and only a plain run of
// digits is a number this question is about.
func (r *Runner) recordExitStatusDeath(operand string) {
	r.exitStatusDeath = 0
	n, err := strconv.Atoi(operand)
	if err != nil {
		return
	}
	r.exitStatusDeath = r.statusDeathSignal(n)
}

// statusDeathSignal is the signal a process ending on status n dies of, in
// the dialect that reads 256 + N on the way out as signal N, and 0 where n is
// no such status or the signal is one this shell does not end by.
func (r *Runner) statusDeathSignal(n int) syscall.Signal {
	if n <= 256 || r.sem().ExitPastTheByteDiesBySignal != Yes {
		return 0
	}
	sig := syscall.Signal(n - 256)
	if signalStops(sig) {
		return 0
	}
	for _, k := range knownSignals {
		if k.Sig == sig {
			if k.Fatal {
				return sig
			}
			return 0
		}
	}
	return 0
}

// dieOfTheExitStatus ends the process by the signal recordExitStatusDeath
// noted, for the shell at the top only: a subshell's `exit 271` is a status
// its parent reads, as it is in the reference.
//
// And where no `exit` operand decided it, by the signal the status the shell
// ends on stands for: a script whose last command left 256 + N dies of N.
// Measured 2026-12-02 on ksh93u+ with `-c`, each shell in a session of its
// own (#7512):
//
//	function f { return 258; }; f                      killed by INT
//	trap 'echo t' TERM; function f { kill -TERM $$; }; f   killed by TERM
//	sleep 5 & kill $!; wait $!                         killed by TERM
//	(exit 271)    function g { return 271; }; (g)      exit 143
//	function f { return 288; }; f                      exit 32
//
// A status a `( … )` left as the last thing the shell runs is that subshell's
// own death, which the shell ends on with 128 + N rather than dying. See
// Runner.tailParensEndOnTheirSignal for where that holds.
func (r *Runner) dieOfTheExitStatus() {
	if r.inSubshell || r.DieBySignal == nil {
		return
	}
	sig := r.exitStatusDeath
	if sig == 0 {
		if r.subshellDeathStatus != 0 && r.status == r.subshellDeathStatus {
			r.status = 128 + r.status - 256
			return
		}
		sig = r.statusDeathSignal(r.status)
	}
	if sig == 0 {
		return
	}
	if err := r.DieBySignal(sig); err != nil {
		r.diagf("kill: %v\n", err)
	}
}

// tailParensEndOnTheirSignal is whether parentheses c, ending on status n, end
// the shell with 128 + N rather than by signal N, in the dialect that reads
// 256 + N on the way out as signal N: only where they are the last thing the
// shell runs, and no trap is left to run after them. Anywhere else the
// status is read at the end like any other 256 + N, and is a death.
//
// Measured 2026-12-25 on ksh93u+ 2012-08-01, each shell in a process group of
// its own, the parent reading the wait status (#7540):
//
//	(exit 271)  true; (exit 271)  false || (exit 271)       exit 143
//	{ (exit 271); }  if true; then (exit 271); fi            exit 143
//	case x in x) (exit 271);; esac  eval "(exit 271)"        exit 143
//	true | (exit 271)  { true | (exit 271); }  ( (exit 271) )  exit 143
//	trap : INT; (exit 271)   trap : DEBUG; (exit 271)        exit 143
//	trap : EXIT; trap - EXIT; (exit 271)                     exit 143
//	(exit 271); exit   (exit 271) && :   time (exit 271)     killed by TERM
//	for i in 1; do (exit 271); done   f(){ (exit 271); }; f  killed by TERM
//	trap : EXIT; (exit 271)   trap "" EXIT; (exit 271)       killed by TERM
//	trap : ERR; (exit 271)                                   killed by TERM
//	the first row from a script file or standard input      killed by TERM
//	(exit 276)  (exit 272)  true | (exit 276)               exit 148, 144, 148
//
// So what decides it is the route to the shell's end — the parentheses as its
// last command, the reach tailPutsNothingBack has, which only a `-c` string
// gives — and not the status: the last row is CONT, URG and CHLD on macOS,
// which a status read at the end hangs on rather than dying of. An EXIT trap,
// even an ignored one, and an ERR trap with something to run are shell code
// after the parentheses, and those read the status as a death. bash 5.3.20,
// zsh 5.9.3 and dash keep only the low eight bits of a subshell's status: 15
// on the rows above that were tried, and 20 for `(exit 276)`.
func (r *Runner) tailParensEndOnTheirSignal(c *syntax.Subshell, n int) bool {
	return r.isTail(c) && r.endsOnASignalStatusAtTheTail(n)
}

// adoptATailElementsSignalStatus carries over to the shell the reading
// tailParensEndOnTheirSignal made in the copy that ran a pipeline's last
// element, where that pipeline is the shell's last: `true | (exit 271)` and
// `true | { (exit 271); }` exit 143 in ksh93u+ like the parentheses alone,
// and `f(){ return 271; }; true | f` dies of TERM.
func (r *Runner) adoptATailElementsSignalStatus(p *syntax.Pipeline, elem *Runner) {
	if elem == nil || elem.subshellDeathStatus == 0 || elem.status != elem.subshellDeathStatus ||
		r.status != elem.status || r.tailPipe != p || len(p.Cmds) < 2 {
		return
	}
	if r.endsOnASignalStatusAtTheTail(r.status) {
		r.subshellDeathStatus = r.status
	}
}

// endsOnASignalStatusAtTheTail is the half of tailParensEndOnTheirSignal that
// is not about which command: the dialect, a status that is 256 plus a named
// signal, not inside a loop, and no trap left to run after the tail.
func (r *Runner) endsOnASignalStatusAtTheTail(n int) bool {
	if n <= 256 || r.sem().ExitPastTheByteDiesBySignal != Yes ||
		syscall.Signal(n-256) > highestNamedSignal() {
		return false
	}
	if r.tailInALoop || r.exitTrap != nil {
		return false
	}
	return r.errTrap == nil || *r.errTrap == ""
}

// statusKeepingASignal is a status operand cut to what this shell holds as a
// status: eight bits, except that the dialect reading 256 + N as signal N's
// status keeps every such number whole. Measured 2026-12-02 on ksh93u+
// 2012-08-01 under `-c` (#7468):
//
//	f(){ return N; }; f; echo $?     257 … 287 kept, 288 is 32, 300 is 44
//	(exit N); echo $?                the same
//	x=$(exit N); echo $?             the same
//	true | (exit 271); echo $?       271
//
// The range is the platform's named signals, so it ends at 256 + 31 here.
// Only the process's own exit is cut to eight bits, and there 256 + N is a
// death instead (Runner.recordExitStatusDeath). bash 5.3.20 is 15 on every
// row. Read rather than asked, as recordExitStatusDeath reads the same axis.
func (r *Runner) statusKeepingASignal(n int) int {
	if n > 256 && r.sem().ExitPastTheByteDiesBySignal == Yes &&
		syscall.Signal(n-256) <= highestNamedSignal() {
		return n
	}
	return mask8(n)
}

// highestNamedSignal is the largest signal number the table names.
func highestNamedSignal() syscall.Signal {
	var top syscall.Signal
	for _, k := range knownSignals {
		top = max(top, k.Sig)
	}
	return top
}
