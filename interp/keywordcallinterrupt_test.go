// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
)

// keywordInterruptSem is keywordDeathSem with an interrupt the shell sent
// itself reading as the death it is, and the answer this file is about.
func keywordInterruptSem(ends Answer) Semantics {
	s := keywordDeathSem(Yes)
	s.SelfSentInterruptShowsItsDeath = Yes
	s.SignalHandlerSeesEarlierStatus = No
	s.InterruptEndsAtAKeywordCallItsCallerHandles = ends
	return s
}

// An INT inside a `function name { … }` call whose own table has no handler
// for it ends the calls up to the frame that has one, in one dialect, where
// the handler runs reading 258 and the frame goes on; in the other it ends
// the shell (#7258).
//
// Measured 2026-12-01, each shell in a session of its own: ksh93u+ writes the
// first column and exits 0, bash 5.3.20 dies of INT for every keyword row.
func TestAnInterruptEndsTheKeywordCallsItsCallerHandles(t *testing.T) {
	killed := leaving{status: 130, died: syscall.SIGINT}
	for _, tc := range []struct {
		name, src string
		yes       leaving
		// no is what the other dialect leaves, where it is more than a
		// death of INT with nothing written.
		no *leaving
	}{
		{
			"a handler standing",
			`trap 'echo i' INT; function f { kill -INT $$; echo inf; }; f; echo "after $?"`,
			leaving{out: "i\nafter 258\n"},
			nil,
		},
		{
			"a handler taken away",
			`trap 'echo i' INT; trap - INT; function f { kill -INT $$; echo inf; }; f; echo "after $?"`,
			killed,
			nil,
		},
		{
			"a call inside the call",
			`trap 'echo i' INT; function g { kill -INT $$; echo ing; }; function f { g; echo "inf $?"; }; f; echo "after $?"`,
			leaving{out: "i\nafter 258\n"},
			nil,
		},
		{
			"inside a POSIX-form call",
			`trap 'echo i' INT; function g { kill -INT $$; echo ing; }; f() { g; echo "inf $?"; }; f; echo "after $?"`,
			leaving{out: "i\ninf 258\nafter 0\n"},
			nil,
		},
		{
			"the nearest handler",
			`trap 'echo top' INT; function g { kill -INT $$; echo ing; }; ` +
				`function f { trap 'echo fi' INT; g; echo "inf $?"; }; f; echo "after $?"`,
			leaving{out: "fi\ninf 258\nafter 0\n"},
			nil,
		},
		{
			"the call's own EXIT trap first",
			`trap 'echo i' INT; function f { trap 'echo "fx $?"' EXIT; kill -INT $$; echo inf; }; f; echo "after $?"`,
			leaving{out: "fx 258\ni\nafter 258\n"},
			&leaving{out: "fx 130\n", status: 130, died: syscall.SIGINT},
		},
		{
			"an ignore the call took away",
			`trap '' INT; function f { trap - INT; kill -INT $$; echo inf; }; f; echo "after $?"`,
			leaving{out: "after 258\n"},
			nil,
		},
		{
			"an exit in the handler",
			`trap 'echo "i $?"; exit 4' INT; function f { kill -INT $$; echo inf; }; f; echo "after $?"`,
			leaving{out: "i 258\n", status: 4},
			nil,
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				want := killed
				if tc.no != nil {
					want = *tc.no
				}
				if answer == Yes {
					want = tc.yes
				}
				got, _ := leavingBy(t, tc.src, keywordInterruptSem(answer), 0, false)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}

// The same from another process, landing while the body runs builtins:
// measured 2026-12-01, `trap 'echo i' INT; function f { while :; do :; done;
// }; f; echo "after $?"` with INT half a second in writes `i` and `after 258`
// in ksh93u+.
func TestAnInterruptFromOutsideEndsTheKeywordCallItsCallerHandles(t *testing.T) {
	const src = `trap 'echo i' INT; function f { :; offer; echo inf; }; f; echo "after $?"`
	got, taken := leavingBy(t, src, keywordInterruptSem(Yes), syscall.SIGINT, true)
	if !taken {
		t.Errorf("not taken")
	}
	if want := (leaving{out: "i\nafter 258\n"}); got != want {
		t.Errorf("ended %+v, want %+v", got, want)
	}
}
