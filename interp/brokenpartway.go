// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"io"
	"os"
	"runtime"
	"syscall"
)

// A write into a pipe whose reader leaves part-way through can raise SIGPIPE
// twice, not once.
//
// The kernel raises the signal for each write(2) that finds the reader gone.
// A pipeline's write end is a blocking descriptor here (see raiseShellEnd), so
// a write bigger than the pipe can take copies what fits and sleeps. If the
// reader leaves then, Linux hands back the short count *and* raises SIGPIPE.
// os.File.Write treats a short count as "write the rest" and calls write(2)
// again. That call finds no reader, returns EPIPE and raises a second SIGPIPE.
// Measured 2026-11-01 in ubuntu:26.04 on a bare blocking pipe whose reader
// closed mid-write: n=8192 with one SIGPIPE, then EPIPE with a second. A write
// that finds the reader already gone raises exactly one.
//
// The shell answers the signal at the write and takes the runtime's copies out
// of the way with a credit for each (see Runner.writeSignalAbsorbed). One
// credit per failed write was one too few for the part-way case. The runtime
// usually merges the two signals into one pending bit, but when its forwarding
// goroutine picks up the first before the retry raises the second, both reach
// the channel. The spare copy was then taken for a PIPE from outside, and the
// shell around a pipeline element ran its own handler for the element's broken
// pipe. Measured with a race build of the interp tests in Linux: 5 of 3000 runs
// of the two element tests in ignoredpipe_test.go ran the outer handler. Every
// one of the 5 came after a write that had gone 8192 bytes before failing, and
// none came after the 2463 writes that failed at 0 bytes (#7201). macOS
// delivers no SIGPIPE for these writes at all, which is why only the Linux leg
// ever saw it.
//
// So a failed write records whether any of it went through, and a broken pipe
// that went part-way is credited for two copies. Where the runtime did merge
// them, the second credit is the one nobody spends, which costs what an unspent
// credit always has: one later copy of the same signal from outside the process.

// pipeBrokenPartWayError is a broken-pipe error from a write that had already put
// some of its bytes into the pipe. It reads as the error it wraps, so the
// wording of the failure and every errors.Is on it are unchanged.
type pipeBrokenPartWayError struct{ err error }

func (e pipeBrokenPartWayError) Error() string { return e.err.Error() }
func (e pipeBrokenPartWayError) Unwrap() error { return e.err }

// failedPartWay is the error to record for a write that wrote n bytes and then
// failed with err: marked when the pipe broke after part of it went through,
// and err unchanged otherwise.
func failedPartWay(n int, err error) error {
	if n > 0 && errors.Is(err, syscall.EPIPE) {
		return pipeBrokenPartWayError{err}
	}
	return err
}

// kernelPipeCopies is how many SIGPIPEs a failed write with err may have had
// the kernel raise: two where the pipe broke part-way, one otherwise.
//
// One either way on darwin, whose kernel raises a single SIGPIPE for a write
// that broke part-way: measured 2026-11-04 on macOS arm64 by asking a kqueue,
// a 1 MiB write whose reader left after 64 KiB came back n=65536 and EPIPE,
// five runs of five, with one SIGPIPE each. Nothing there reached the shell
// until a front end began passing the kernel's copies on (see
// driver/signalobserver_darwin.go), so the count went unchecked; two would
// leave a credit standing to swallow the next PIPE sent from outside.
func kernelPipeCopies(err error) int {
	var partWay pipeBrokenPartWayError
	if errors.As(err, &partWay) && runtime.GOOS != "darwin" {
		return 2
	}
	return 1
}

// standardStreamPipeCopies is how many more SIGPIPEs than the kernel's each
// broken write to w hands the shell: one where w is the process's standard
// output or error on darwin, none otherwise.
//
// os.File raises a SIGPIPE of its own at a write to descriptor 1 or 2 that
// fails with EPIPE, after the kernel's, which is how a Go program dies of a
// closed standard output. On Linux it usually folds into the kernel's copy,
// both arriving before os/signal has read either. On darwin the runtime drops
// the kernel's copy and a front end passes it on separately, so the two are
// two arrivals: measured 2026-11-04, the kernel's one SIGPIPE and one more on
// a subscribed channel for a write to os.Stdout, and only the kernel's for the
// same broken pipe on descriptor 7. Uncredited, the second ran a top-level
// PIPE handler a second time for one broken write.
//
// Asked of the descriptor through a raw read, because os.File's Fd would put
// the file in blocking mode as a side effect.
func standardStreamPipeCopies(w io.Writer) int {
	if runtime.GOOS != "darwin" {
		return 0
	}
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return 0
	}
	standard := false
	_ = rc.Control(func(fd uintptr) { standard = fd == 1 || fd == 2 })
	if standard {
		return 1
	}
	return 0
}

// A builtin can fail more than one write, and each one raised its own.
//
// writeFailed keeps one error for builtinWriteStatus to answer, but the kernel
// raised SIGPIPE for every write that found the reader gone, and `printf` writes
// once per pass over its format. `{ printf '%s\n' "$big" "$big" "$big" "$big";
// } | true` under `trap 'echo outer >&2' PIPE` is four failed writes and four
// SIGPIPEs. Credited for the last write alone, the other three reached the shell
// around the pipeline as PIPEs from outside, and its handler ran three times for
// the element's broken pipe: 200 of 200 runs of a race build in Linux, and the
// same three when the element had a handler of its own (#7288). Measured
// 2026-11-01 on that printf, bash 5.3.20, bash 3.2, dash and ksh93 never run the
// outer handler, and run an element's own handler once.
//
// So every failed write is counted, and the credit is the total.

// writeFailedAfter records a builtin's output write that wrote n bytes and then
// failed with err: the error the dispatcher answers, and the copies it raised.
func (r *Runner) writeFailedAfter(n int, err error) {
	err = failedPartWay(n, err)
	r.writeFailed = err
	r.countPipeCopies(err)
}

// heldWriteFailed records what writing out a held builtin's output did. The
// first failure is the one answered, and every one is counted.
func (r *Runner) heldWriteFailed(err error) {
	if err == nil {
		return
	}
	if r.writeFailed == nil {
		r.writeFailed = err
	}
	r.countPipeCopies(err)
}

// countPipeCopies adds the SIGPIPEs a failed write with err may have raised.
func (r *Runner) countPipeCopies(err error) {
	if errors.Is(err, syscall.EPIPE) {
		r.writePipeCopies += kernelPipeCopies(err)
	}
}
