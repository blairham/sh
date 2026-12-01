// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "syscall"

// A background job is a forked process in every shell this one models, so a
// `kill` it aims at the shell's own pid is a signal from another process —
// the same thing as `/bin/kill` from outside — and not a copy signaling the
// shell it is part of. Measured 2026-11-01 and again 2026-11-30 under `-c`,
// each shell in a process group of its own, ksh93u+ 2012-08-01:
//
//	trap 'echo bye' EXIT; p=$$; (sleep 0.3; kill -TERM $p) &
//	(trap 'echo sub' EXIT; sleep 1; echo s2); echo after
//
// is `bye` alone in ksh93, killed by TERM: the signal lands on the builtin
// `sleep` the unforked `( … )` is running and ends it there, as one sent by
// a real other process does here already (unforkeddeath.go). This shell took
// the job's kill as a copy's self-signal, recorded the death for the top and
// let the parentheses run on, writing `s2` and `sub` before `bye` (#7260).
//
// So the job's signal is offered to the route a front end hands an outside
// signal down, and recorded as a copy's only where that route does not take
// it. The route takes one only where the dialect has something to run first
// and its outside-death rules say so, which is what keeps this from moving
// any shell whose answer for a real outside signal it does not already hold.
// A library Runner, which no front end listens for, is left as it was.
func (r *Runner) aJobsSignalComesFromOutside(sig syscall.Signal) bool {
	if r.inJob == nil || !r.sigs().outside.heard.Load() {
		return false
	}
	_, _, taken := r.fatalSignalTaker()(sig)
	return taken
}
