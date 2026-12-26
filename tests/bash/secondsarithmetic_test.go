// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"
	"time"
)

// An assignment to SECONDS is read as arithmetic. Measured 2026-12-26 after
// `sleep 1.3` on bash 5.3.20: `SECONDS=` reads 0 and `x=3; SECONDS=x+1`
// reads 4, where this read the uptime both times (#7779). A valueless
// `local SECONDS` is still an ordinary empty variable here, unlike zsh's.
//
// The runner starts a hundred seconds in the past, so a clock that does not
// restart reads 100 and no row waits on a timer.
func TestAnAssignmentToSecondsIsArithmetic(t *testing.T) {
	start := time.Now().Add(-100 * time.Second)
	for _, c := range []struct{ src, want string }{
		{"SECONDS=; echo $SECONDS\n", "0\n"},
		{"x=3; SECONDS=x+1; echo $SECONDS\n", "4\n"},
		// Controls: an unassigned clock reads the uptime, and bash's local
		// is an empty variable rather than a clock.
		{"echo $SECONDS\n", "100\n"},
		{"f() { local SECONDS; echo \"[$SECONDS]\"; }; f\n", "[]\n"},
	} {
		if got, _ := runBashClock(t, func() time.Time { return start }, c.src); got != c.want {
			t.Errorf("%q: wrote %q, want %q", c.src, got, c.want)
		}
	}
}
