// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// **A signal a thread has taken but not yet handled is in flight, and is
// waited out before the flush** (#7935). The kernel's own window — a thread
// that dequeued the signal and was preempted before the runtime's handler ran
// — cannot be forced from a test, so this builds the state it leaves behind:
// a thread with the signal blocked and pending on it, which is what /proc
// shows for a thread between taking a signal and finishing its handler. The
// runtime cannot have the signal while that lasts, which is checked, so the
// wait is the only thing that can hand it over by the time the flush runs.
//
// SIGWINCH because its default does nothing: a TERM aimed at the test binary
// would end it if anything went wrong.
func TestASignalAThreadHasNotYetHandledIsWaitedOut(t *testing.T) {
	const sig = syscall.SIGWINCH
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sig)
	defer signal.Stop(ch)

	taken := make(chan error, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Never unlocked: the thread ends with the goroutine, and its mask
		// with it.
		runtime.LockOSThread()
		set, old := uint64(1)<<(sig-1), uint64(0)
		if err := threadSigmask(sigBlock, &set, &old); err != nil {
			taken <- err
			return
		}
		taken <- syscall.Tgkill(os.Getpid(), syscall.Gettid(), sig)
		<-release
		// Delivered here, on this thread, as the mask comes off.
		_ = threadSigmask(sigSetmask, &old, nil)
	}()
	if err := <-taken; err != nil {
		t.Fatal(err)
	}

	// The control: the instrument sees the state, and nothing else can.
	if !signalInFlight(sig) {
		t.Fatal("a signal pending on a thread that blocks it is not in flight")
	}
	flushSignals(sig)
	select {
	case <-ch:
		t.Fatal("the runtime had the signal while its thread still blocked it")
	default:
	}

	close(release)
	awaitSignalInFlight(sig, nil, time.Minute)
	flushSignals(sig)
	select {
	case <-ch:
	default:
		t.Fatal("the signal was not handed over once the wait for it returned")
	}
	<-done
}

// flushSignals returns once os/signal has handed every arrival the runtime
// had received to every channel, as answeredSoFarFor's flush does.
func flushSignals(sig os.Signal) {
	probe := make(chan os.Signal, 1)
	signal.Notify(probe, sig)
	signal.Stop(probe)
}

const (
	sigBlock   = 0
	sigSetmask = 2
)

// threadSigmask is rt_sigprocmask(2) on the calling thread.
func threadSigmask(how int, set, old *uint64) error {
	var o uintptr
	if old != nil {
		o = uintptr(unsafe.Pointer(old))
	}
	s := uintptr(unsafe.Pointer(set))
	_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGPROCMASK, uintptr(how), s, o, sigsetBytes, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
