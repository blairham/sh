// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"sync"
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
//
// A TERM a program sends as it exits is the same race one signal over, where
// the shell takes a death to run its EXIT trap first: the same kqueue notes it
// once the watch listens for one, and settleDeaths waits on it (#7767).

// sentQueue is the kqueue noting the signals in sentBook.noting, or 0 while
// there is none.
var sentQueue atomic.Int32

// sentBook is what the kqueue notes, and what it has reported for one signal
// while it was asked about another: one read drains every signal's count.
var sentBook struct {
	mu      sync.Mutex
	noting  map[syscall.Signal]bool
	pending map[syscall.Signal]int64
}

// heldForInterrupts reports whether fd is sentQueue's descriptor.
func heldForInterrupts(fd int) bool {
	held := sentQueue.Load()
	return held != 0 && int(held) == fd
}

// noteInterruptsSent starts noting SIGINT, if nothing is yet. Called as a hold
// first subscribes the watch. Where it cannot, interruptsSent answers none,
// and the end of a hold is what it was before.
func noteInterruptsSent() { noteSent(syscall.SIGINT) }

// noteDeathsSent starts noting SIGTERM, as the watch first listens for it to
// hand the shell a death. Where it cannot, deathsSent answers none.
func noteDeathsSent() { noteSent(syscall.SIGTERM) }

// noteSent starts noting sig, making the kqueue if there is none yet.
//
// The descriptor is lifted above every number a script can name, as the
// observer's is.
func noteSent(sig syscall.Signal) {
	sentBook.mu.Lock()
	defer sentBook.mu.Unlock()
	if sentBook.noting[sig] {
		return
	}
	kq := int(sentQueue.Load())
	if kq == 0 {
		made, err := syscall.Kqueue()
		if err != nil {
			return
		}
		lifted, err := fcntl(made, syscall.F_DUPFD_CLOEXEC, lowDescriptorCeiling+1)
		_ = syscall.Close(made)
		if err != nil {
			return
		}
		kq = lifted
		sentQueue.Store(int32(kq))
	}
	if _, err := syscall.Kevent(kq, []syscall.Kevent_t{signalEvent(sig)}, nil, nil); err != nil {
		return
	}
	if sentBook.noting == nil {
		sentBook.noting = map[syscall.Signal]bool{}
		sentBook.pending = map[syscall.Signal]int64{}
	}
	sentBook.noting[sig] = true
}

// interruptsSent reports how many SIGINTs were sent to the process since it
// last asked, without waiting.
func interruptsSent() int64 { return sentSince(syscall.SIGINT) }

// deathsSent reports how many SIGTERMs were sent to the process since it last
// asked, without waiting.
func deathsSent() int64 { return sentSince(syscall.SIGTERM) }

// sentSince reports how many of sig were sent since it was last asked about,
// keeping what the kqueue reports for the others for when they are.
func sentSince(sig syscall.Signal) int64 {
	sentBook.mu.Lock()
	defer sentBook.mu.Unlock()
	kq := int(sentQueue.Load())
	if kq == 0 || !sentBook.noting[sig] {
		return 0
	}
	events := make([]syscall.Kevent_t, len(sentBook.noting))
	n, err := syscall.Kevent(kq, nil, events, &syscall.Timespec{})
	if err == nil {
		for _, e := range events[:n] {
			sentBook.pending[syscall.Signal(e.Ident)] += e.Data
		}
	}
	sent := sentBook.pending[sig]
	delete(sentBook.pending, sig)
	return sent
}

// forgetSignalsSent stops noting anything. Called with fatalWatch.mu held, as
// the watch is taken down; the next hold, or death listened for, starts
// afresh.
func forgetSignalsSent() {
	sentBook.mu.Lock()
	defer sentBook.mu.Unlock()
	kq := sentQueue.Swap(0)
	if kq != 0 {
		_ = syscall.Close(int(kq))
	}
	sentBook.noting, sentBook.pending = nil, nil
}
