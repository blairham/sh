// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A member a POSIX-form function writes, under a `function`-form caller
// holding a local of the member's first segment, is the caller's own member
// and goes when the caller returns. The POSIX-form body has no scope of its
// own and runs in the caller's, so its write is the one the same line would
// make in the caller's body. Measured 2026-12-28 against ksh93u+ 2012-08-01
// (`/bin/ksh`), `-c` and script files, five runs a row, every run identical.
// Before this the member outlived the caller (#8029).
//
// The rule is "whose scope the body runs in decides". The minimal pair is the
// first two rows: the same write under the same caller, by a POSIX-form body
// (the caller's member, gone after it) and by a `function`-form body (the
// shell's member, hidden from the caller).
func TestAMemberAPosixFormCallWritesIsItsCallersOwn(t *testing.T) {
	t.Parallel()
	const f = `function f { typeset a=1; g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`
	for _, c := range []struct{ name, src, want string }{
		{"the pair: a POSIX-form body", `a=0; g() { a.b=2; }; ` + f, "f [2]\n[]\n"},
		{"the pair: a function-form body", `a=0; function g { a.b=2; }; ` + f, "f []\n[2]\n"},
		{"no shell's own a", `g() { a.b=2; }; ` + f, "f [2]\n[]\n"},
		{
			"control: no local in the caller",
			`a=0; g() { a.b=2; }; function f { g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`,
			"f [2]\n[2]\n",
		},
		{
			"two members and the value",
			`a=0; g() { a.b=2; a.c=3; }; function f { typeset a=1; g; echo "f [${a.b}] [${a.c}] [$a]"; }; ` +
				`f; echo "[${a.b}] [${a.c}] [$a]"`,
			"f [2] [3] [1]\n[] [] [0]\n",
		},
		{"through two POSIX-form calls", `a=0; g() { h; }; h() { a.b=2; }; ` + f, "f [2]\n[]\n"},
		{
			"a function-form caller of the caller",
			`a=0; g() { a.b=2; }; function f { typeset a=1; g; }; function k { f; echo "k [${a.b}]"; }; k; echo "[${a.b}]"`,
			"k []\n[]\n",
		},
		{
			"a local with no value",
			`a=0; g() { a.b=2; }; function f { typeset a; g; echo "f [${a.b}]"; }; f; echo "[${a.b}]"`,
			"f [2]\n[]\n",
		},
		{"control: a member that was there before", `a=0; a.b=7; g() { a.b=2; }; ` + f, "f [2]\n[7]\n"},
		{
			"beside a member the caller writes",
			`a=0; function f { typeset a=1; g() { a.b=2; }; g; a.c=3; echo "f [${a.b}] [${a.c}]"; }; ` +
				`f; echo "[${a.b}] [${a.c}]"`,
			"f [2] [3]\n[] []\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
