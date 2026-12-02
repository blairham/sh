// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strconv"
	"syscall"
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
// A status a `( … )` left is that subshell's own death, which its parent
// reads as a killed child and ends on with 128 + N rather than dying. See
// Runner.subshellDeathStatus.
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
