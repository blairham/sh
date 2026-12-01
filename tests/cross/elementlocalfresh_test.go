// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A subscripted declaration operand in a ksh93 `function` body makes a fresh
// indexed local: it keeps neither the outer name's kind, its value nor its
// freeze, and the trace names the element at its index. bash asks about the
// outer name first and refuses over its freeze (#4163).
//
// Measured 2026-12-01 under `-c` on ksh93u+ 2012-08-01 and bash 5.3.20
// (#7206).
func TestASubscriptedOperandsLocalStartsFresh(t *testing.T) {
	for _, tc := range []struct{ dialect, src, want string }{
		{
			"ksh", `typeset -A a=([j]=1); function f { typeset a[k]=1; typeset -p a; }; f; typeset -p a`,
			"typeset -a a=(1)\ntypeset -A a=([j]=1)\n",
		},
		{
			"ksh", `typeset -A a; readonly a; function f { typeset a[k]=1; typeset -p a; }; f; typeset -p a`,
			"typeset -a a=(1)\ntypeset -r -A a=()\n",
		},
		{"ksh", `typeset -a a; readonly a; function f { typeset a[1]=1; echo in=$?; }; f`, "in=0\n"},
		{
			"ksh", `b=1; function f { typeset b[1]=2; typeset -p b; }; f; typeset -p b`,
			"typeset -a b=([1]=2)\nb=1\n",
		},
		{"ksh", `typeset -A a; function f { set -x; typeset a[""]=1; }; f 2>&1`, "+ a[0]=1\n+ typeset a\n"},
		// Controls: an indexed outer array, a POSIX-form body (no local),
		// and bash's freeze refusal.
		{
			"ksh", `a=(1 2); function f { typeset a[1]=9; typeset -p a; }; f; typeset -p a`,
			"typeset -a a=([1]=9)\ntypeset -a a=(1 2)\n",
		},
		{"ksh", `b=1; f() { typeset b[1]=2; }; f; typeset -p b`, "typeset -a b=(1 2)\n"},
		{"bash", `readonly q; f() { local q[0]=v 2>/dev/null; echo "in=$?"; }; f`, "in=1\n"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
