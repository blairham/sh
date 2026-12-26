// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"os"
	"os/signal"
	"syscall"
	"testing"
)

// **The end of a hold waits for a SIGINT the kernel says was sent until the
// runtime has handed it over** (#7720). On this kernel the wait for a program
// can return before the runtime has had a signal the program sent as it
// exited, so the end of the hold asks the kernel, and waits.
//
// The signal is sent from here, and the watch's hearing of it is stood in for
// by the test, so each half is decided rather than raced: what the end of the
// hold would wait on is not done before the hearing, and is done after it.
func TestTheEndOfAHoldWaitsForAnInterruptTheKernelSaysWasSent(t *testing.T) {
	fatalWatch.mu.Lock()
	up := fatalWatch.ch != nil
	fatalWatch.mu.Unlock()
	if up || interruptQueue.Load() != 0 {
		t.Skip("a watch is up in this process, and would hear the signal itself")
	}
	// So the runtime's default does not end the test binary.
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGINT)
	defer signal.Stop(c)

	noteInterruptsSent()
	defer forgetInterruptsSent()
	if interruptQueue.Load() == 0 {
		t.Fatal("the kqueue noting SIGINT could not be made")
	}
	if interruptsToAwait() != nil {
		t.Fatal("nothing was sent, and the end of a hold would wait anyway")
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	<-c
	passed := interruptsToAwait()
	if passed == nil {
		t.Fatal("a SIGINT was sent, and the end of a hold would not wait for it")
	}
	select {
	case <-passed:
		t.Fatal("the end of a hold would stop waiting before the watch heard the SIGINT")
	default:
	}
	interruptsHeard.note()
	<-passed

	if interruptsToAwait() != nil {
		t.Fatal("the same SIGINT was waited for twice")
	}
}
