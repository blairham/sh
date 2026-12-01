// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration's `name+=value` operand the utility reads itself — quoted, or
// produced by an expansion — is an append in ksh93, where the same text
// written as an assignment word is refused as the name `x+`.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c` (#7202).
func TestAnAppendOperandTheUtilityReads(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`x=0; typeset 'x+=5'; echo "st=$? x=$x"`, "st=0 x=05\n"},
		{`x=0; export 'x+=5'; echo "st=$? x=$x"`, "st=0 x=05\n"},
		{`x=a; readonly 'x+=b'; echo "st=$? x=$x"`, "st=0 x=ab\n"},
		{`x=0; v="x+=5"; typeset "$v"; echo "st=$? x=$x"`, "st=0 x=05\n"},
		{`typeset -a m=(1); typeset 'm+=2'; typeset -p m`, "typeset -a m=(12)\n"},
		{`typeset -A m=([j]=1); typeset 'm+=x'; typeset -p m`, "typeset -A m=([0]=x [j]=1)\n"},
		// The control: the assignment word is refused, at 1 behind `command`
		// so the script goes on (the value lands anyway, #6510).
		{`x=0; command typeset x+=5 2>/dev/null; echo "st=$? x=$x"`, "st=1 x=05\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			out, _, err := presets["ksh"].Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
