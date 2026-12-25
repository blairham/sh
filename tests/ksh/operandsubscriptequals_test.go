// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration operand's `=` is looked for after its subscript (#6781).
// Measured 2026-10-16 on ksh93u+ 2012-08-01 from a script file.
func TestADeclarationOperandsSubscriptMayHoldAnEquals(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"typeset -A m; typeset 'm[a=b]=w'; v='m[c=d]=x'; typeset \"$v\"; typeset -p m\n", "typeset -A m=([a=b]=w [c=d]=x)\n"},
		{"typeset -A m; typeset 'm[b[1]=2]=v'; typeset -p m\n", "typeset -A m=(['b[1]=2']=v)\n"},
	} {
		if out, _ := answersRun(t, c.src); out != c.want {
			t.Errorf("%q\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}

// A valueless operand whose subscript holds `=` is taken whole: the
// subscript is evaluated, as `x[1]`'s would be, and the element is declared.
// It was cut at that `=` and refused as `x[a`. Measured 2026-12-25 on ksh93u+
// from a script file and under `-c` (#7639).
func TestAValuelessOperandsSubscriptMayHoldAnEquals(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"typeset \"x[a=1]\"; echo \"t $? $a\"; typeset -p x\n", "t 0 1\ntypeset -a x=([0]=)\n"},
		{"typeset -A m; typeset \"m[a=1]\"; typeset -p m\n", "typeset -A m=([a=1]=)\n"},
		{"readonly \"y[b=2]\"; echo \"ro $? $b\"\n", "ro 0 2\n"},
	} {
		if out, _ := answersRun(t, c.src); out != c.want {
			t.Errorf("%q\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
