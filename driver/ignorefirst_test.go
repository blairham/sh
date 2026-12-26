// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build darwin || linux

package driver

import (
	"os"
	"os/signal"
	"syscall"
	"testing"
)

// A signal the shell traps must not kill it while a window ignores the signal
// for a child's start, and the runtime's ignore has a gap in which it can: its
// own handler still installed, and the signal no longer marked as handled, so
// an arrival is forwarded to the process's original default (#7637). Nothing
// outside the runtime can hold that gap open, so what is checked is what an
// arrival in it would meet: the kernel must already be ignoring the signal by
// the time os/signal is told to.
//
// USR2, which nothing in this test binary subscribes to or ignores, so the
// process starts each row with the runtime's own handler on it and the row's
// question is the first ignore of the signal, which is the one that can kill.
//
// After the join for any watch an earlier test set up and left, though: its
// prime has the kernel ignoring USR2 until its goroutine subscribes, and the
// row would otherwise read that ignore as its own (#7702).
func TestTheKernelIgnoresASignalBeforeTheRuntimeIsTold(t *testing.T) {
	const sig = syscall.SIGUSR2
	awaitTheWatch()
	if signal.Ignored(sig) {
		t.Skip("born ignoring USR2: nothing for the gap to forward to but the ignore")
	}
	for _, c := range []struct {
		name   string
		ignore func()
	}{
		{"a child's start", func() {
			_ = startWithDispositions([]syscall.Signal{sig}, nil, func() error { return nil })
		}},
		{"trap ''", func() { setSignalDisposition(sig, true) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The runtime's handler back on, and the ignore off, however the
			// row left it.
			t.Cleanup(func() {
				ch := make(chan os.Signal, 1)
				signal.Notify(ch, sig)
				signal.Stop(ch)
				beforeTheRuntimeIgnores = nil
			})
			if ignoredByTheKernel(sig) {
				t.Fatal("the kernel ignores USR2 before the row, so the row cannot show it was told")
			}
			var asked, ignored int
			beforeTheRuntimeIgnores = func(s syscall.Signal) {
				if s != sig {
					return
				}
				asked++
				if ignoredByTheKernel(sig) {
					ignored++
				}
			}
			c.ignore()
			if asked == 0 {
				t.Fatal("os/signal was never told to ignore USR2, so the row asked nothing")
			}
			if ignored != asked {
				t.Errorf("the kernel was ignoring USR2 at %d of %d runtime ignores, want all", ignored, asked)
			}
		})
	}
}

// The kernel told first does not cover a signal the runtime's handler had
// already been handed when the ignore began: that one is forwarded to the
// disposition the runtime found when it first installed its handler, which
// for a signal the process was born at the default is the default (#7637's
// gap, from the other side). So the watch's subscriptions are made over an
// ignore, once, which is what the runtime records as its forward from then
// on. Nothing outside the runtime can read that record, so what is checked is
// what the subscription finds: both the kernel and os/signal already ignoring
// the signal at the moment it is made. After the join for an earlier test's
// watch, as above, so its goroutine's subscription cannot land in a row.
func TestTheWatchSubscribesOverAnIgnore(t *testing.T) {
	const sig = syscall.SIGUSR2
	awaitTheWatch()
	if signal.Ignored(sig) {
		t.Skip("born ignoring USR2: the forward is the ignore already")
	}
	for _, c := range []struct {
		name      string
		subscribe func()
	}{
		{"the watch's subscription", func() {
			ch := make(chan os.Signal, 1)
			notifyPrimed(ch, sig)
			signal.Stop(ch)
		}},
		{"a signal primed ahead of its subscription", func() {
			// The prime is spent here, so the subscription after it, as
			// the goroutine's is, asks only what the prime left.
			primeAhead(sig)
			ch := make(chan os.Signal, 1)
			notifyPrimed(ch, sig)
			signal.Stop(ch)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Whatever an earlier watch in this binary primed, this row asks
			// the question again.
			primed.mu.Lock()
			delete(primed.done, sig)
			primed.mu.Unlock()
			t.Cleanup(func() { beforeTheRuntimeSubscribes = nil })
			var asked, ignored int
			beforeTheRuntimeSubscribes = func(s syscall.Signal) {
				if s != sig {
					return
				}
				asked++
				if ignoredByTheKernel(sig) && signal.Ignored(sig) {
					ignored++
				}
			}
			c.subscribe()
			if asked == 0 {
				t.Fatal("nothing subscribed to USR2, so the row asked nothing")
			}
			if ignored != asked {
				t.Errorf("USR2 was ignored at %d of %d subscriptions, want all", ignored, asked)
			}
			if signal.Ignored(sig) {
				t.Error("USR2 is still ignored after the subscription")
			}
		})
	}
}
