// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cross_test

import (
	"strings"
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
	for _, c := range []struct {
		dialect, between string
		notice           bool
		status           string
	}{
		{"ksh", "/bin/sleep 0.2", false, "st=286"},
		{"ksh", "/usr/bin/true", false, "st=286"},
		{"ksh", "x=$(/usr/bin/true)", false, "st=286"},
		{"dash", "/bin/sleep 0.2", false, "st=158"},
		{"dash", "/usr/bin/true", false, "st=158"},

		// The controls: nothing reaped between, and the dialect that says it
		// whatever came first.
		{"ksh", ":", true, "st=286"},
		{"dash", ":", true, "st=158"},
		{"bash", "/bin/sleep 0.2", true, "st=158"},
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
