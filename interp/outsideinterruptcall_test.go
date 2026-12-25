// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
)

// The `$?` the EXIT trap reads after an INT from another process, inside a
// function, in the dialect where a death inside one shows as the call killed
// by it (#7569).
//
// Measured 2026-12-25 against ksh93u+ 2012-08-01, each shell in a session of
// its own, `trap 'echo "bye $?"' EXIT` in front, INT sent while the body loops
// in builtins that each leave 1: `bye 1` for the POSIX-form call and for two
// of them, `bye 258` for `function f` and for either form inside or around
// one; TERM is `bye 271` for both forms and `kill -INT $$` in the body is
// `bye 258` for both. So the signal and its route decide whether the form
// counts, and a `function` call standing decides the status. This shell wrote
// `bye 258` for the POSIX form and what the shell held for the keyword one,
// and 130 for `kill -INT $$` in a keyword call, where the trap that call held
// went uncounted. `offer` hands the signal over as the front end does, and `!
// offer` leaves 1.
func TestAnOutsideInterruptShowsTheExitTrapWhatAKeywordCallLeft(t *testing.T) {
	const trap = `trap 'echo "bye $?"' EXIT; `
	const body = `(exit 7); ! offer; echo inf`
	diedOf := func(out string, sig syscall.Signal) leaving {
		return leaving{out: out, status: 128 + int(sig), died: sig}
	}
	for _, tc := range []struct {
		name, src string
		sig       syscall.Signal
		yes, no   leaving
	}{
		{
			name: "the POSIX form", src: `f() { ` + body + `; }; f; echo after`, sig: syscall.SIGINT,
			yes: diedOf("bye 1\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
		{
			name: "two POSIX-form calls", src: `f() { ` + body + `; }; h() { f; }; h; echo after`, sig: syscall.SIGINT,
			yes: diedOf("bye 1\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
		{
			name: "the keyword form", src: `function f { ` + body + `; }; f; echo after`, sig: syscall.SIGINT,
			yes: diedOf("bye 258\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
		{
			name: "a POSIX-form call inside a keyword one",
			src:  `f() { ` + body + `; }; function g { f; }; g; echo after`, sig: syscall.SIGINT,
			yes: diedOf("bye 258\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
		{
			name: "a keyword call inside a POSIX-form one",
			src:  `function g { ` + body + `; }; f() { g; }; f; echo after`, sig: syscall.SIGINT,
			yes: diedOf("bye 258\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
		// The pair holding the form fixed: TERM shows the call killed by it.
		{
			name: "TERM in the POSIX form", src: `f() { ` + body + `; }; f; echo after`, sig: syscall.SIGTERM,
			yes: diedOf("bye 271\n", syscall.SIGTERM), no: diedOf("bye 271\n", syscall.SIGTERM),
		},
		{
			name: "at the top", src: body + `; echo after`, sig: syscall.SIGINT,
			yes: diedOf("bye 1\n", syscall.SIGINT), no: diedOf("bye 1\n", syscall.SIGINT),
		},
		// And the pair holding the signal fixed: sent by the body, both
		// forms show the call killed by it.
		{
			name: "kill in the POSIX form", src: `f() { (exit 7); kill -INT $$; echo inf; }; f; echo after`,
			yes: diedOf("bye 258\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
		{
			name: "kill in the keyword form", src: `function f { (exit 7); kill -INT $$; echo inf; }; f; echo after`,
			yes: diedOf("bye 258\n", syscall.SIGINT), no: diedOf("bye 258\n", syscall.SIGINT),
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				want := tc.no
				if answer == Yes {
					want = tc.yes
				}
				sem := keywordDeathSem(Yes)
				sem.InterruptEndsAtAKeywordCallItsCallerHandles = Yes
				sem.OutsideInterruptPassesAPosixCall = answer
				got, _ := leavingBy(t, trap+tc.src, sem, tc.sig, tc.sig != 0)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}
