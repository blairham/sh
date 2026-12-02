// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAnInterruptEndsAKeywordCallItsCallerHandles: an INT the shell sends
// itself inside a `function name { … }` call ends the calls up to the frame
// whose handler stands, which runs reading 258 (#7258). Measured 2026-12-01 on
// ksh93u+ 2012-08-01, `-c`, each shell in a session of its own, every row. See
// interp.Semantics.InterruptEndsAtAKeywordCallItsCallerHandles.
func TestAnInterruptEndsAKeywordCallItsCallerHandles(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"the issue's row", `trap 'echo i' INT; function f { kill -INT $$; echo inf; }; f; echo "after $?"`, "i\nafter 258\n"},
		{
			"two calls", `trap 'echo i' INT; function g { kill -INT $$; echo ing; }; ` +
				`function f { g; echo "inf $?"; }; f; echo "after $?"`,
			"i\nafter 258\n",
		},
		{
			"the POSIX-form caller goes on", `trap 'echo i' INT; function g { kill -INT $$; echo ing; }; ` +
				`f() { g; echo "inf $?"; }; f; echo "after $?"`,
			"i\ninf 258\nafter 0\n",
		},
		{
			"twice", `trap 'echo i' INT; function f { kill -INT $$; echo inf; }; f; echo "one $?"; f; echo "two $?"`,
			"i\none 258\ni\ntwo 258\n",
		},
		{
			"an ignore the inner call's caller took away", `trap '' INT; function g { kill -INT $$; echo ing; }; ` +
				`function f { trap - INT; g; echo "inf $?"; }; f; echo "after $?"`,
			"after 258\n",
		},
		// The control: the POSIX-form call is no boundary at all.
		{"the POSIX form", `trap 'echo i' INT; f() { kill -INT $$; echo inf; }; f; echo "after $?"`, "i\ninf\nafter 0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}
