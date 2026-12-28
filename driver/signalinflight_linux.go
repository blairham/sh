// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"bytes"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// A TERM a program sends this shell as it exits can still be on its way to the
// runtime once the wait for that program has returned, and this kernel can be
// asked whether one is — not whether one was sent, which it does not record,
// but whether a thread of this process is still between taking a signal and
// finishing the runtime's handler for it (#7935).
//
// # The race
//
// kill(2) puts the signal in the process's shared pending set and the kernel
// picks a thread to take it. The thread dequeues it on its way back to user
// mode, and can be preempted there before the runtime's handler runs.
// Meanwhile the thread that waited for the program is woken by its exit and
// carries on: settleDeaths' flush reaches only what the runtime has had, finds
// nothing, and the script goes on — and if the taking thread does not run
// again before the process exits, the death is lost and the shell exits 0.
// Locking the script to the leader (mainthread_linux.go) does not close it:
// the kernel passes over a thread that already has a signal pending or is
// inside a handler, and an EXIT trap moves the wait off the leader anyway.
//
// # What can be seen
//
// Not the dequeued signal itself: ShdPnd in /proc/self/status no longer has it
// (0 of ~3500 settles, #7935). But a thread that has taken one has the
// handler's mask on before it leaves the kernel — signal_delivered applies
// sa_mask while the frame is set up — and the runtime installs every handler
// with every signal in its mask. So until that handler returns, the thread's
// SigBlk in /proc/self/task/<tid>/status has the signal's bit, and no thread
// running Go code ever has it: nothing in this shell blocks a signal on Linux.
// A signal not yet dequeued shows in ShdPnd, and one aimed at a thread in its
// SigPnd. Once none of the three has the bit, any TERM sent before the wait
// returned has reached the runtime, and the flush after this finds it.
//
// The runtime also masks everything for a moment as it starts a thread or
// forks, and a handler for another signal — the program's own SIGCHLD most
// often — has the bit too. Those end on their own, as fast as the handler for
// a TERM does, so they cost a short wait and never a wrong answer.
//
// Measured 2026-12-27, debian bookworm-slim on linux/arm64, --cpus=1 shared by
// six runners and six busy loops, a Go program that waits for a child that
// sends it TERM and exits, then flushes os/signal as settleDeaths does: with
// the same /proc reads made and ignored, 8 of 1004 runs did not have the TERM
// at the flush; waiting until no thread had it in flight, 0 of 917, and the
// wait found one in flight in 81 of them.

// awaitDeathsInFlight returns once no thread of the process is between taking
// a SIGTERM and finishing the runtime's handler for it, as far as /proc can
// say. For answeredSoFarFor's reason it also returns once the watch is waiting
// on the shell, and it gives up after sentButUnheardGrace.
func awaitDeathsInFlight() {
	if signal.Ignored(syscall.SIGTERM) {
		return
	}
	awaitSignalInFlight(syscall.SIGTERM, waitingOnTheShell(), sentButUnheardGrace)
}

// awaitInterruptsInFlight is awaitDeathsInFlight for SIGINT, as a hold ends
// (#7956). The race is the same one: a program that sends this shell SIGINT
// and exits wakes the wait for it while the thread that took the signal can
// still be short of the runtime's handler, and an interrupt the watch hears of
// after the hold has ended is taken as one that came after the program, which
// ends the shell where bash carries on. Measured 2026-12-27 in the setup
// above, with SIGINT for SIGTERM: with the /proc reads made and ignored, 4 of
// 1833 runs did not have the SIGINT at the flush; waiting it out, 0 of 1839.
func awaitInterruptsInFlight() {
	if signal.Ignored(syscall.SIGINT) {
		return
	}
	awaitSignalInFlight(syscall.SIGINT, waitingOnTheShell(), sentButUnheardGrace)
}

// inFlightPoll is how long awaitSignalInFlight sleeps between looks: about
// what a handler takes once its thread runs again.
const inFlightPoll = 50 * time.Microsecond

// whileASignalIsInFlight, when set, runs each time awaitSignalInFlight finds
// a signal in flight. Nil outside tests: it is how one lets a signal a thread
// is made to hold through once the wait for it has seen it, and only then.
var whileASignalIsInFlight func()

// awaitSignalInFlight returns once signalInFlight says no for sig, once
// giveWay is closed, or once grace has passed.
func awaitSignalInFlight(sig syscall.Signal, giveWay <-chan struct{}, grace time.Duration) {
	deadline := time.Now().Add(grace)
	for signalInFlight(sig) && time.Now().Before(deadline) {
		if whileASignalIsInFlight != nil {
			whileASignalIsInFlight()
		}
		select {
		case <-giveWay:
			return
		case <-time.After(inFlightPoll):
		}
	}
}

// signalInFlight reports whether sig is pending for the process, or pending
// or blocked on any of its threads. Where /proc cannot be read it reports no,
// which leaves the settle what it was before.
func signalInFlight(sig syscall.Signal) bool {
	bit := uint64(1) << (uint(sig) - 1)
	if b, err := os.ReadFile("/proc/self/status"); err == nil && statusMask(b, "ShdPnd")&bit != 0 {
		return true
	}
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return false
	}
	for _, t := range tasks {
		b, err := os.ReadFile("/proc/self/task/" + t.Name() + "/status")
		if err != nil {
			// Gone since the listing: a thread that exited has nothing in
			// flight.
			continue
		}
		if (statusMask(b, "SigPnd")|statusMask(b, "SigBlk"))&bit != 0 {
			return true
		}
	}
	return false
}

// statusMask reads the hexadecimal signal mask on the line of a
// /proc/<pid>/status file that starts with name and a colon, or 0.
func statusMask(status []byte, name string) uint64 {
	for line := range bytes.Lines(status) {
		rest, ok := bytes.CutPrefix(line, []byte(name+":"))
		if !ok {
			continue
		}
		v, err := strconv.ParseUint(string(bytes.TrimSpace(rest)), 16, 64)
		if err != nil {
			return 0
		}
		return v
	}
	return 0
}
