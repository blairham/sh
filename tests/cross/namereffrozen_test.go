// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A frozen name takes no reference however the operand reached the utility.
// In a POSIX-form function ksh93 makes no local, so a quoted or expanded
// `typeset -n 'b=x'` reaches the frozen global and is refused; a keyword
// function's local is a different cell and takes it. A valueless `typeset -n`
// over a frozen name reports a bad held value first and the freeze after it.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c` (#7203).
func TestAFrozenNameTakesNoReference(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`readonly b=1; x=5; f() { typeset -n 'b=x'; echo "in=$? b=$b"; }; f; echo "st=$? b=$b"`, ""},
		{`readonly b=1; x=5; f() { v=b=x; typeset -n "$v"; echo "in=$? b=$b"; }; f; echo "st=$? b=$b"`, ""},
		{`x=1; readonly b=x; typeset -n b; echo "st=$? b=$b"`, ""},
		{`readonly b; f() { typeset -n b; echo "in=$?"; }; f; echo "st=$?"`, ""},
		// The controls: a keyword function's local takes the reference, and
		// a name nothing froze is aimed as before.
		{`readonly b=1; x=5; function f { typeset -n 'b=x'; echo "in=$? b=$b"; }; f; echo "st=$? b=$b"`, "in=0 b=5\nst=0 b=1\n"},
		{`good=G; r=good; typeset -n r; echo "$r"`, "G\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			out, _, err := presets["ksh"].Combined(t, dialecttest.Base{Dir: t.TempDir()}, "exec 2>/dev/null; "+tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
