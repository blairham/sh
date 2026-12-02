// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestATrapInASubshellCatchesForTheShell: a trap set inside a `( … )` or
// `$( … )` has the shell catching the signal, so a later `function name { …
// }` call ends on it at 271 and the shell goes on (#7259). Measured
// 2026-12-01 on ksh93u+ 2012-08-01, `-c`, each shell in a session of its own,
// every row. See interp.Semantics.TrapInASubshellCatchesForTheShell.
func TestATrapInASubshellCatchesForTheShell(t *testing.T) {
	const call = `function f { kill -TERM $$; echo inf; }; f; echo "after $?"`
	for _, c := range []struct{ name, src, want string }{
		{"the issue's row", `(trap 'echo s' TERM); ` + call, "after 271\n"},
		{"a trap taken away inside", `(trap 'echo s' TERM; trap - TERM); ` + call, "after 271\n"},
		{"an EXIT trap", `(trap 'echo x' EXIT); ` + call, "x\nafter 271\n"},
		{"a substitution", `x=$(trap 'echo s' TERM); ` + call, "after 271\n"},
		{"after a program", `(trap 'echo s' TERM; /usr/bin/true); ` + call, "after 271\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}
