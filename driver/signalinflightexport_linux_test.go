// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"os"
	"runtime"
	"sync"
	"syscall"
)

// HoldAnInterruptInFlightForTest leaves a SIGINT in flight as the first hold
// ends: a thread blocks it and sends it to itself, which is the state a thread
// that took one and was preempted before the runtime's handler leaves behind
// (#7956). The thread lets it go once the wait for a signal in flight has seen
// it, or once release is called, whichever is first. release returns only once
// the watch has answered it, so a shell that never waited for it hears of it
// after the hold has ended, and is answered for that before anything it then
// writes goes through.
func HoldAnInterruptInFlightForTest() (release func()) {
	var start, letGo sync.Once
	ch := make(chan struct{})
	unblocked := make(chan struct{})
	let := func() {
		// Where no hold has ended yet there is nothing to let go, and
		// none is held from then on.
		start.Do(func() { close(unblocked) })
		letGo.Do(func() { close(ch) })
		<-unblocked
	}
	asTheHoldEnds = func() {
		start.Do(func() {
			sent := make(chan struct{})
			go func() {
				// Never unlocked: the thread ends with the goroutine, and
				// its mask with it.
				runtime.LockOSThread()
				set, old := uint64(1)<<(syscall.SIGINT-1), uint64(0)
				_ = threadSigmask(sigBlock, &set, &old)
				_ = syscall.Tgkill(os.Getpid(), syscall.Gettid(), syscall.SIGINT)
				close(sent)
				<-ch
				// Handled here, on this thread, as the mask comes off.
				_ = threadSigmask(sigSetmask, &old, nil)
				close(unblocked)
			}()
			<-sent
		})
	}
	whileASignalIsInFlight = let
	return func() {
		let()
		answeredSoFarFor(syscall.SIGINT, false)
	}
}
