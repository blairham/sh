// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"
	"time"
)

// A valueless local SECONDS starts its own clock at 0. A local of any slot the
// shell fixes keeps the outer name's numeric letters (#7779). Measured
// 2026-12-26 on zsh 5.9.3 under `-f`, after `sleep 1.3`:
//
//	f() { local SECONDS; sleep 0.1; print $SECONDS }        0
//	typeset -F SECONDS;   the same f                        0.1066450000
//	typeset -F 3 SECONDS; f() { local SECONDS=2 }           2.000
//	typeset -i 8 SECONDS; f() { local SECONDS }             8#0
//	typeset -i 16 SHLVL;  f() { local SHLVL; typeset -p }   typeset -i16 SHLVL=0
//	typeset -F 3 SECONDS; f() { local -h SECONDS; … }       typeset SECONDS=''
//
// Before the fix the first read 1, the whole uptime. The second read 1 as
// an integer, because the shadow had taken the float letter off.
//
// The runner starts a hundred seconds in the past, so a clock that does not
// restart reads 100 and no row waits on a timer.
func TestALocalSecondsStartsItsOwnClockInTheSlotsLetters(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{
			"f() { local SECONDS; print $SECONDS; typeset -p SECONDS; }; f\n",
			"0\ntypeset -i10 SECONDS=0\n",
		},
		{"f() { typeset SECONDS; print $SECONDS; }; f\n", "0\n"},
		// The float letter the global carries, with its places.
		{
			"typeset -F SECONDS; f() { local SECONDS; print ${SECONDS%.*} ${#${SECONDS#*.}} ${(t)SECONDS}; }; f\n",
			"0 10 float-local-special\n",
		},
		{"typeset -F 3 SECONDS; f() { local SECONDS; print ${SECONDS%.*} ${#${SECONDS#*.}}; }; f\n", "0 3\n"},
		{"typeset -F 3 SECONDS; f() { local SECONDS=2; print $SECONDS; }; f\n", "2.000\n"},
		// The runner's clock is stopped, so work between the assignment and
		// the read moves nothing. This row read 2.0xx on every run while
		// SECONDS read the wall clock past the Clock hook, which is what the
		// row above did once on a loaded runner (#8067).
		{"typeset -F 3 SECONDS; f() { local SECONDS=2; repeat 20000 :; print $SECONDS; }; f\n", "2.000\n"},
		{"typeset -F 3 SECONDS; f() { local SECONDS; SECONDS=7; print $SECONDS; }; f\n", "7.000\n"},
		// A letter on the line still wins over the slot's.
		{"typeset -F 3 SECONDS; f() { local -F 1 SECONDS; print $SECONDS; }; f\n", "0.0\n"},
		// And an integer base, on SECONDS and on the integer slots.
		{"typeset -i 8 SECONDS; f() { local SECONDS; print $SECONDS; }; f\n", "8#0\n"},
		{"typeset -i 16 SHLVL; f() { local SHLVL; typeset -p SHLVL; }; f\n", "typeset -i16 SHLVL=0\n"},
		{"typeset -i 16 COLUMNS; f() { local COLUMNS; typeset -p COLUMNS; }; f\n", "typeset -i16 COLUMNS=0\n"},
		// Controls. A hidden local is an ordinary parameter and keeps nothing.
		// The caller's clock and letters are its own again after the return.
		// A local of a slot nobody gave a base to lists in base 10.
		{"typeset -F 3 SECONDS; f() { local -h SECONDS; typeset -p SECONDS; }; f\n", "typeset SECONDS=''\n"},
		{"typeset -F 3 SECONDS; f() { local SECONDS; }; f; print ${SECONDS%.*} ${#${SECONDS#*.}}\n", "100 3\n"},
		{"f() { local SHLVL; typeset -p SHLVL; }; f\n", "typeset -i10 SHLVL=0\n"},
		{"typeset -u v=x; f() { local v; typeset -p v; }; f\n", "typeset v=''\n"},
	} {
		if got := runZshStartedEarlier(t, 100*time.Second, c.src); got != c.want {
			t.Errorf("%q: wrote %q, want %q", c.src, got, c.want)
		}
	}
}

// An assignment to SECONDS is read as arithmetic. Measured 2026-12-26 after
// `sleep 1.3` on zsh 5.9.3, bash 5.3.20 and ksh93u+: `SECONDS=` reads 0 and
// `x=3; SECONDS=x+1` reads 4, where this read the uptime both times (#7779).
func TestAnAssignmentToSecondsIsArithmetic(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"SECONDS=; print $SECONDS\n", "0\n"},
		{"SECONDS=' '; print $SECONDS\n", "0\n"},
		{"x=3; SECONDS=x+1; print $SECONDS\n", "4\n"},
		{"SECONDS='2*3'; print $SECONDS\n", "6\n"},
	} {
		if got := runZshStartedEarlier(t, 100*time.Second, c.src); got != c.want {
			t.Errorf("%q: wrote %q, want %q", c.src, got, c.want)
		}
	}
}
