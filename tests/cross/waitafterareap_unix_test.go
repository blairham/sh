// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestAWaitIsQuietForADeathAProgramsReapSaw: a `wait` that names a job a
// signal ended says nothing in ksh93 and dash when a program the shell ran in
// the foreground was reaped after the death, and writes its notice when the
// `wait` is the first to see it; bash writes the notice either way. The
// status is the signal's in every row (#7249). Measured 2026-12-01 on ksh93u+
// 2012-08-01, dash and bash 5.3.20, each in a process group of its own. See
// interp.Semantics.WaitIsQuietForADeathAForegroundReapSaw.
func TestAWaitIsQuietForADeathAProgramsReapSaw(t *testing.T) {
	// `kill` returns when the signal is sent, not when the job has died of
	// it, so a fast program run straight after can be reaped before the
	// death, and then the `wait` really is the first to see it (#7572). The
	// script therefore waits for the kernel to have let go of the pid first.
	// It waits in a job of its own, because a program the shell reaps in the
	// foreground is the thing under test, and the `:` controls show that
	// this wait is not counted as one. `/bin/kill` and not the builtin: the
	// builtin answers for an ended job from the shell's table and not from
	// the kernel. Once the pid is gone the shell's own waiter has reaped it,
	// and Runner.awaitAReapedProgramsJob makes the next foreground reap see
	// that. No timer is involved; the loop ends when the pid does.
	const killed = "/bin/sleep 5 & p=$!; /bin/sleep 0.3; kill -USR1 $p; " +
		"{ while /bin/kill -0 $p 2>/dev/null; do :; done; } & wait $!; "
	// The host's number for USR1: 30 on darwin, 10 on Linux. ksh93 reports
	// a signal death as 256 plus it, dash and bash as 128 plus it.
	ksh := "st=" + strconv.Itoa(256+int(syscall.SIGUSR1))
	posix := "st=" + strconv.Itoa(128+int(syscall.SIGUSR1))
	for _, c := range []struct {
		dialect, between string
		notice           bool
		status           string
	}{
		{"ksh", "/bin/sleep 0.2", false, ksh},
		{"ksh", "/usr/bin/true", false, ksh},
		{"ksh", "x=$(/usr/bin/true)", false, ksh},
		{"dash", "/bin/sleep 0.2", false, posix},
		{"dash", "/usr/bin/true", false, posix},

		// The controls: nothing reaped between, and the dialect that says it
		// whatever came first.
		{"ksh", ":", true, ksh},
		{"dash", ":", true, posix},
		{"bash", "/bin/sleep 0.2", true, posix},
	} {
		t.Run(c.dialect+"/"+c.between, func(t *testing.T) {
			_, out, errs := runInAGroup(t, c.dialect, killed+c.between+"; wait $p; echo st=$?")
			if !strings.Contains(out, c.status) {
				t.Errorf("printed %q, want %s", out, c.status)
			}
			if said := strings.Contains(errs, "signal 1"); said != c.notice {
				t.Errorf("wrote %q to standard error, want a notice %v", errs, c.notice)
			}
		})
	}
}
