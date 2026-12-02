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
	const killed = "/bin/sleep 5 & /bin/sleep 0.3; kill -USR1 $!; "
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
			_, out, errs := runInAGroup(t, c.dialect, killed+c.between+"; wait $!; echo st=$?")
			if !strings.Contains(out, c.status) {
				t.Errorf("printed %q, want %s", out, c.status)
			}
			if said := strings.Contains(errs, "signal 1"); said != c.notice {
				t.Errorf("wrote %q to standard error, want a notice %v", errs, c.notice)
			}
		})
	}
}
