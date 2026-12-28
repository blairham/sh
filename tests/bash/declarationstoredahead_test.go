// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// bash stores a declaration's scalar operand behind its redirections, so a
// redirection that fails leaves the name as it was. Measured 2026-12-28 on
// 5.3.20 from script files and `-c`, five runs each (#8053): the control for
// ksh93, which stores it first. See interp/declarationstoredahead.go.
func TestADeclarationIsStoredBehindItsRedirections(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		{"a scalar", `x=0; typeset x=1 2>/dev/null >/nope/x; echo "[$x]"`, "[0]\n"},
		{
			"a function's scalar",
			`f() { typeset c=1 2>/dev/null >/nope/x; echo "in[$c]"; }; c=9; f`, "in[9]\n",
		},
		{"an integer", `typeset -i n=1+1 2>/dev/null >/nope/x; echo "[$n]"`, "[]\n"},
		// And `export`'s, on the same panel (#8064).
		{"an export", `x=0; command export x=1 2>/dev/null >/nope/x; echo "[$x]"`, "[0]\n"},
		{"a function's export", `f() { command export y=1 2>/dev/null >/nope/x; }; f; echo "[$y]"`, "[]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runBash(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
