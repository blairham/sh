// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/blairham/sh/internal/sigbook"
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

// Telling the kernel first closes the gap to a signal that arrives after the
// ignore has begun. It does not close it to one that arrived just before: the
// kernel had already handed that one to the runtime's handler, and if the
// handler reads the runtime's mark after the ignore has cleared it, the
// signal is forwarded all the same, and the handler puts the default back on
// its way to dying of it. Which forward the runtime makes is the disposition
// it found when it first installed its handler, and for a signal the process
// was born at the default that stays the default until a subscription
// re-installs the handler over an ignore. So the first ignore of a signal in
// the process's life could still end it, on Linux CI, where the runtime's
// threads really do run beside each other: the dash row of
// TestASubshellThatSignalsItsOwnGroupDiesOfIt had the shell end by USR1, with
// nothing written, at about 4 runs in 1000 under load, on a tree that already
// had the kernel told first. That is a USR1 sent to the group by one pipeline
// element at the very moment another ignores it for `/bin/cat`'s start. The
// death did not go through dieBySignal, and nothing else in this process
// puts USR1 at its default, so it was the runtime's forward.
//
// So that first ignore is made where nothing can be on its way: as the watch
// for fatal signals subscribes, before the shell has run anything another
// process could have seen. The subscription that follows records the ignore
// as the forward, and every later ignore of the signal, in a window or for
// `trap ''`, forwards an arrival in its gap to the ignore.

// primeTheForward ignores each of sigs a window may later ignore, once in the
// process's life, so that the subscription made just after it records SIG_IGN
// as the runtime's forward. The caller subscribes straight afterwards, and
// puts back what the ignore took from interp's subscriptions.
//
// Not HUP and INT: an ignore recorded as the forward for those is one the
// runtime puts back when their last subscription goes, which would leave the
// shell ignoring them (see letGoOfTheWatch). Their first ignore keeps the
// narrower gap described above.
func primeTheForward(sigs ...os.Signal) {
	primed.mu.Lock()
	defer primed.mu.Unlock()
	for _, s := range sigs {
		sig, ok := s.(syscall.Signal)
		if !ok || !passedToAChild(sig) || sig == syscall.SIGHUP || sig == syscall.SIGINT {
			continue
		}
		if primed.done[sig] {
			continue
		}
		if primed.done == nil {
			primed.done = map[syscall.Signal]bool{}
		}
		primed.done[sig] = true
		if signal.Ignored(sig) {
			continue
		}
		_ = ignoreInTheKernel(sig)
		signal.Ignore(sig)
	}
}

// primed is the signals primeTheForward has seen to. The runtime keeps its
// forward for the life of the process, so once is enough, and a watch set up
// again after a run has let it go finds nothing left to do.
var primed struct {
	mu   sync.Mutex
	done map[syscall.Signal]bool
}

// notifyPrimed is signal.Notify with the forward primed first: see
// primeTheForward. What the prime's ignore took from interp's own
// subscriptions goes back from the book.
func notifyPrimed(ch chan<- os.Signal, sigs ...os.Signal) {
	primeTheForward(sigs...)
	if beforeTheRuntimeSubscribes != nil {
		for _, s := range sigs {
			if sig, ok := s.(syscall.Signal); ok {
				beforeTheRuntimeSubscribes(sig)
			}
		}
	}
	signal.Notify(ch, sigs...)
	sigbook.PutBack(sigs...)
}

// primeAhead primes the forward for signals the watch subscribes to later, on
// its own goroutine, and puts back what the ignore took from interp's own
// subscriptions. Until that subscription the kernel drops them, which is
// what the runtime did with them before the watch was up. And whichever
// subscription comes first after the ignore, the watch's or another's,
// records the ignore as the forward.
//
// Not TERM or PIPE: the front end subscribes to TERM for an interactive shell
// beside the watch, and a prime made there would take that subscription away.
// Their first ignore keeps the narrower gap.
func primeAhead(sigs ...os.Signal) {
	primeTheForward(sigs...)
	sigbook.PutBack(sigs...)
}

// beforeTheRuntimeSubscribes, when set, runs just before notifyPrimed
// subscribes. Nil outside tests: it is where one can ask whether what the
// subscription is about to record as the forward is the ignore.
var beforeTheRuntimeSubscribes func(syscall.Signal)
