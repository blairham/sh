// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"syscall"
	"testing"

	. "github.com/blairham/sh/interp"
)

// **A self-sent INT shows the EXIT trap the status of a command INT killed, in
// the dialect that reads it so** — Semantics.SelfSentInterruptShowsItsDeath.
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `trap 'echo "bye $?"' EXIT;
// (exit 7)` and then the line: `kill -INT $$` and `! kill -INT $$` read `bye
// 258` where TERM reads `bye 7`, and every shell dies of the signal (#7152).
// TERM is the control: it reads the status before the `kill` either way.
func TestASelfSentInterruptShowsItsDeathToTheExitTrap(t *testing.T) {
	const trap = `trap 'echo "bye $?"' EXIT; (exit 7); `
	for _, tc := range []struct {
		name, src string
		sig       syscall.Signal
		yes, no   string
	}{
		{"INT", "kill -INT $$; echo after", syscall.SIGINT, "bye 258\n", "bye 7\n"},
		{"a negated INT", "! kill -INT $$; echo after", syscall.SIGINT, "bye 258\n", "bye 7\n"},
		{"TERM", "kill -TERM $$; echo after", syscall.SIGTERM, "bye 7\n", "bye 7\n"},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				s := selfAimedSem(No, No)
				s.SignalDeathStatusIsTwoFiftySix = Yes
				s.SelfSentInterruptShowsItsDeath = answer
				want := tc.no
				if answer == Yes {
					want = tc.yes
				}
				got, _ := leavingBy(t, trap+tc.src, s, 0, false)
				if got.out != want || got.died != tc.sig {
					t.Errorf("ended %+v, want out %q and death by %v", got, want, tc.sig)
				}
			})
		}
	}
}
