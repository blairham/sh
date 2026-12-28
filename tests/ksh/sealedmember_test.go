// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A member a `function` body writes, under a caller holding a local of the
// member's first segment, is a member of the shell's own name. The body reads
// past the caller's local, so the caller does not see the member, and the
// shell's own name keeps it after the calls. Measured 2026-12-28 against
// ksh93u+ 2012-08-01 (`/bin/ksh`), `-c` and script files, five runs a row,
// every run identical. Before this the caller saw the member, and a member
// made under a caller that had already written one of its own was lost at the
// caller's return (#8015).
//
// The rule is "whose parent the member is decides". The minimal pair is the
// first two rows: the same write by the same body, seen by a caller that has
// no local a and hidden from one that has.
func TestAMemberASealedCallWritesIsTheShellsOwn(t *testing.T) {
	t.Parallel()
	const g = `a=0; function g { a.b=2; }; `
	for _, c := range []struct{ name, src, want string }{
		{"the pair: no local in the caller", g + `function f { g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`, "f [2]\n[2]\n"},
		{"the pair: a local in the caller", g + `function f { typeset a=1; g; echo "f [${a.b}] [$a]"; }; f; echo "[${a.b}] [$a]"`, "f [] [1]\n[2] [0]\n"},
		{"a member that was there before", `a=0; a.b=7; function g { a.b=2; }; function f { typeset a=1; g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`, "f []\n[2]\n"},
		{
			"beside a member of the caller's own",
			`a=0; function g { a.c=2; }; function f { typeset a=1; a.b=5; g; echo "f [${a.b}] [${a.c}]"; }; f; echo "[${a.b}] [${a.c}]"`,
			"f [5] []\n[] [2]\n",
		},
		{"read back in the call", `a=0; function g { a.b=2; echo "g [${a.b}]"; }; function f { typeset a=1; g; echo "f [${a.b}]"; }; f`, "g [2]\nf []\n"},
		{"a typeset", `a=0; function g { typeset a.b=2; }; function f { typeset a=1; g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`, "f []\n[2]\n"},
		{"a call between", `a=0; function k { a.b=2; }; function g { k; echo "g [${a.b}]"; }; function f { typeset a=1; g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`, "g [2]\nf []\n[2]\n"},
		{
			"two callers with locals",
			g + `function h { typeset a=H; g; echo "h [${a.b}]"; }; function f { typeset a=1; h; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`,
			"h []\nf []\n[2]\n",
		},
		{"the caller writes it after", g + `function f { typeset a=1; g; a.b=9; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`, "f [9]\n[2]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
