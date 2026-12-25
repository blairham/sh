// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"os/signal"
	"syscall"
)

// ignoreSignals is signal.Ignore with the kernel told first, so that a signal
// arriving while the runtime switches its handling off is dropped rather than
// killing the process (#7637).
//
// The runtime's ignore is two steps: it marks the signal as one it no longer
// handles, and then it sets SIG_IGN. Between the two its own handler is still
// installed, and a signal that reaches that handler in the gap is "not ours"
// and is forwarded to whatever disposition the process had before the
// runtime first installed one. For a signal the process was born at the
// default, that is the default, and for USR1 the default ends the process.
// After one window the forwarded disposition is SIG_IGN, recorded when a
// subscription put the handler back, so it is the *first* ignore of a
// signal in the process's life that can kill it.
//
// That is a trapped signal killing the shell. The bash row of
// TestASubshellThatSignalsItsOwnGroupDiesOfIt that ignores USR1 for `/bin/cat`
// while another element sends USR1 to the group put the two at the same
// moment by design, and on macOS CI the shell died at the top, by USR1, with
// nothing written. Measured 2026-12-25 with Go 1.27.5 on darwin/arm64, a
// program holding the runtime in that gap (its handling mark cleared, its
// handler installed) and sending itself USR1: killed by USR1; the same after
// one earlier ignore and subscription: survives; the same with the kernel
// told SIG_IGN first: survives.
//
// So the kernel is told first, directly, where this platform says how. Then
// the handler is not reached in the gap at all; the runtime's own SIG_IGN
// follows and agrees with it. Only signals a window may put on the process
// at all, which leaves the faults and PROF to the runtime: an ignore the
// kernel holds for those would never be undone by anything os/signal does.
func ignoreSignals(sigs ...syscall.Signal) {
	for _, sig := range sigs {
		if passedToAChild(sig) {
			_ = ignoreInTheKernel(sig)
		}
		if beforeTheRuntimeIgnores != nil {
			beforeTheRuntimeIgnores(sig)
		}
		signal.Ignore(sig)
	}
}

// beforeTheRuntimeIgnores, when set, runs just before os/signal is told to
// ignore a signal. Nil outside tests: it is where one can ask the kernel what
// a signal arriving in the runtime's gap would meet.
var beforeTheRuntimeIgnores func(syscall.Signal)
