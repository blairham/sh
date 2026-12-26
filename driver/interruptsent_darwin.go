// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"sync/atomic"
	"syscall"
)

// A SIGINT a program sends this shell as it exits can still be on its way to
// the runtime once the wait for that program has returned, on this kernel.
//
// The kernel hands a signal sent to the process to one thread of its choosing,
// and only that thread runs the handler, whenever it next runs. The thread
// that waited for the program is woken by the program's exit and need not be
// the one chosen, so it can carry on before the runtime has had the signal at
// all — and then the flush settleInterrupts makes, which reaches only what the
// runtime has had, finds nothing, and the interrupt is answered after the hold
// it arrived during. On Linux the waiting thread takes any signal still
// pending for the process on its way back from the wait, so it cannot get
// ahead of one.
//
// A kqueue knows sooner. EVFILT_SIGNAL is noted as the signal is sent, in the
// sender's kill, so a program that sent one before exiting has had it noted
// before its exit wakes the wait (see signalobserver_darwin.go for what else
// it sees). So once a hold has begun this kqueue is asked, at the end of each
// hold, whether a SIGINT was sent, and the end waits for the runtime to hand
// it over (#7720). Measured 2026-12-26 on macOS arm64, 18000 runs of a
// program that sends its parent SIGINT and exits, the parent waiting for it
// and then flushing os/signal as settleInterrupts does: 6 times the runtime
// had not had the signal yet, the kqueue had noted it all 6 times, and it
// never failed to note one the runtime had had.

// interruptQueue is the kqueue noting SIGINT, or 0 while there is none.
var interruptQueue atomic.Int32

// heldForInterrupts reports whether fd is interruptQueue's descriptor.
func heldForInterrupts(fd int) bool {
	held := interruptQueue.Load()
	return held != 0 && int(held) == fd
}

// noteInterruptsSent starts noting SIGINT, if nothing is yet. Called with
// fatalWatch.mu held, as a hold first subscribes the watch. Where it cannot,
// interruptsSent answers none, and the end of a hold is what it was before.
//
// The descriptor is lifted above every number a script can name, as the
// observer's is.
func noteInterruptsSent() {
	if interruptQueue.Load() != 0 {
		return
	}
	kq, err := syscall.Kqueue()
	if err != nil {
		return
	}
	lifted, err := fcntl(kq, syscall.F_DUPFD_CLOEXEC, lowDescriptorCeiling+1)
	_ = syscall.Close(kq)
	if err != nil {
		return
	}
	if _, err := syscall.Kevent(lifted, []syscall.Kevent_t{signalEvent(syscall.SIGINT)}, nil, nil); err != nil {
		_ = syscall.Close(lifted)
		return
	}
	interruptQueue.Store(int32(lifted))
}

// interruptsSent reports how many SIGINTs were sent to the process since it
// last asked, without waiting. Called with interruptsLook.mu held.
func interruptsSent() int64 {
	kq := int(interruptQueue.Load())
	if kq == 0 {
		return 0
	}
	events := make([]syscall.Kevent_t, 1)
	n, err := syscall.Kevent(kq, nil, events, &syscall.Timespec{})
	if err != nil || n == 0 {
		return 0
	}
	return events[0].Data
}

// forgetInterruptsSent stops noting SIGINT. Called with fatalWatch.mu held, as
// the watch is taken down; the next hold starts afresh.
func forgetInterruptsSent() {
	kq := interruptQueue.Swap(0)
	if kq != 0 {
		_ = syscall.Close(int(kq))
	}
}
