// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import (
	"testing"

	. "github.com/blairham/sh/interp"
)

// A trap set inside a `( … )` or `$( … )` has the shell catching the signal
// in one dialect, so a later `function name { … }` call ends on it rather
// than the shell; in the other the subshell's traps were its own (#7259).
//
// Measured 2026-12-01, each shell in a session of its own, `function f { kill
// -TERM $$; echo inf; }; f; echo "after $?"` behind each prefix: ksh93u+
// writes the first column and exits 0, bash 5.3.20 dies of TERM. The
// POSIX-form call and a pipeline element that is not the last die in both.
func TestATrapInASubshellCatchesForTheShellInOneDialect(t *testing.T) {
	const call = `function f { kill -TERM $$; echo inf; }; f; echo "after $?"`
	for _, tc := range []struct {
		name, src string
		yes       leaving
	}{
		{"a handler", `(trap 'echo s' TERM); ` + call, leaving{out: "after 271\n"}},
		{"an ignore", `(trap '' TERM); ` + call, leaving{out: "after 271\n"}},
		{"an EXIT trap", `(trap 'echo x' EXIT); ` + call, leaving{out: "x\nafter 271\n"}},
		{"a substitution", `x=$(trap 'echo s' TERM); ` + call, leaving{out: "after 271\n"}},
		{"nested", `( (trap 'echo s' TERM) ); ` + call, leaving{out: "after 271\n"}},
		{"another signal", `(trap 'echo s' USR1); ` + call, killedByTERM("")},
		{
			"the POSIX form", `(trap 'echo s' TERM); f() { kill -TERM $$; echo inf; }; f; echo "after $?"`,
			killedByTERM(""),
		},
	} {
		for _, answer := range []Answer{Yes, No} {
			t.Run(tc.name+"/"+answer.String(), func(t *testing.T) {
				want := killedByTERM("")
				if tc.name == "an EXIT trap" {
					want = killedByTERM("x\n")
				}
				if answer == Yes {
					want = tc.yes
				}
				sem := keywordDeathSem(Yes)
				sem.TrapInASubshellCatchesForTheShell = answer
				got, _ := leavingBy(t, tc.src, sem, 0, false)
				if got != want {
					t.Errorf("ended %+v, want %+v", got, want)
				}
			})
		}
	}
}
