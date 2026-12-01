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
	if err != nil || n <= 256 || r.sem().ExitPastTheByteDiesBySignal != Yes {
		return
	}
	sig := syscall.Signal(n - 256)
	if signalStops(sig) {
		return
	}
	for _, k := range knownSignals {
		if k.Sig == sig {
			if k.Fatal {
				r.exitStatusDeath = sig
			}
			return
		}
	}
}

// dieOfTheExitStatus ends the process by the signal recordExitStatusDeath
// noted, for the shell at the top only: a subshell's `exit 271` is a status
// its parent reads, as it is in the reference.
func (r *Runner) dieOfTheExitStatus() {
	if r.exitStatusDeath == 0 || r.inSubshell || r.DieBySignal == nil {
		return
	}
	if err := r.DieBySignal(r.exitStatusDeath); err != nil {
		r.diagf("kill: %v\n", err)
	}
}
