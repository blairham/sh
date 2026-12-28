// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver_test

import (
	"os"
	"testing"

	"github.com/blairham/sh/driver"
	"github.com/blairham/sh/interp"
)

// inFlightInterrupt, set, has the shell half leave a SIGINT in flight as the
// hold ends.
const inFlightInterrupt = "SH_TEST_INTERRUPT_IN_FLIGHT"

// runInFlightAsAShell is the shell half of
// TestAnInterruptStillInFlightAsTheHoldEndsIsHeld.
func runInFlightAsAShell() {
	src := os.Getenv(heldScript)
	if src == "" || os.Getenv(inFlightInterrupt) == "" {
		return
	}
	writeNoCore()
	sh := shell()
	sh.Semantics.InterruptWaitsForTheProgram = interp.InterruptWaitsForAnyProgram
	sh.Semantics.SignalDeathStatusIsTwoFiftySix = interp.No
	sh.Semantics.ChildInterruptEndsTheScript = interp.No
	release := driver.HoldAnInterruptInFlightForTest()
	sh.Stdout = releasingWriter{w: os.Stdout, release: release}
	os.Exit(driver.MainArgs(sh, []string{"testsh", "-c", src}))
}

// **An interrupt a thread has taken but not yet handled as the hold ends is
// held for the program** (#7956). It is #7935's race with SIGINT: the thread
// that took the signal can be preempted short of the runtime's handler while
// the wait for the program returns, and an interrupt heard of after the hold
// is taken as one that came after the program, which ends the shell where
// bash carries on. Measured 2026-12-27 under load, a Go program waiting for
// `dash -c 'kill -INT $PPID'` and then flushing: 4 of 1833 runs did not have
// the signal at the flush.
//
// The preemption cannot be forced, so the shell half builds the state it
// leaves: as the hold ends, a thread blocks SIGINT and sends it to itself. It
// lets it go once the wait for a signal in flight has seen it, or otherwise at
// the first thing the script writes after the program — by when a shell that
// did not wait has dropped its hold, and dies of it.
func TestAnInterruptStillInFlightAsTheHoldEndsIsHeld(t *testing.T) {
	runInFlightAsAShell()
	const name = "TestAnInterruptStillInFlightAsTheHoldEndsIsHeld"
	const src = `/bin/sh -c :; echo after`
	t.Setenv(inFlightInterrupt, "1")
	ws, out := heldRun(t, name, src, interp.InterruptWaitsForAnyProgram)
	if ws.Signaled() {
		t.Fatalf("%s: killed by %v, wrote %q; want %q at 0: the interrupt was heard of after the hold ended",
			src, ws.Signal(), out, "after\n")
	}
	if ws.ExitStatus() != 0 || out != "after\n" {
		t.Errorf("%s: exit %d, wrote %q; want %q at 0", src, ws.ExitStatus(), out, "after\n")
	}
}
