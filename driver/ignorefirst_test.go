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
func TestTheKernelIgnoresASignalBeforeTheRuntimeIsTold(t *testing.T) {
	const sig = syscall.SIGUSR2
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
