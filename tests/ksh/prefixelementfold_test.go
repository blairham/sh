// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAKeptSubscriptedPrefixKeepsTheArraysLetters pins #7017: an element a
// kept prefix writes into an array whose letters rewrite it is stored through
// the letters, the array keeps them and its other elements, and the entries
// behind see the element rewritten. Measured 2026-12-25 on ksh93u+
// 2012-08-01, `-c`.
//
// What decides is that the entry writes an element and not the name: holding
// the route fixed, `x=3+4 :` over a `typeset -i x` still makes the name a
// plain scalar. A regular builtin's and a `function`-form call's prefix are
// put back, and are the controls. See interp/prefixfreshcell.go and
// interp/prefixheldfold.go.
func TestAKeptSubscriptedPrefixKeepsTheArraysLetters(t *testing.T) {
	const setup = "typeset -ia n=(1 2 3); f() { echo \"y=$y\"; }; function g { echo \"y=$y\"; }\n"
	for _, c := range []struct{ name, src, want string }{
		{"a special builtin", `n[1]=4+4 :; typeset -p n`, "typeset -a -i n=(1 8 3)\n"},
		{"eval", `n[1]=4+4 eval :; typeset -p n`, "typeset -a -i n=(1 8 3)\n"},
		{"a POSIX-form function", `n[1]=4+4 f >/dev/null; typeset -p n`, "typeset -a -i n=(1 8 3)\n"},
		{"past the end", `n[5]=2*3 :; typeset -p n`, "typeset -a -i n=([0]=1 [1]=2 [2]=3 [5]=6)\n"},
		{"an integer scalar made an array", `typeset -i m=5; m[1]=2+2 :; typeset -p m`, "typeset -a -i m=(5 4)\n"},
		{"a table", `typeset -iA h=([a]=1 [b]=2); h[a]=3+3 :; typeset -p h`, "typeset -A -i h=([a]=6 [b]=2)\n"},
		{
			"an expression that will not evaluate", `n[1]=1+ :; echo st=$?`,
			"ksh: line 2: 1+: more tokens expected\n",
		},

		// The entries behind see the element rewritten.
		{"seen by eval", `n[1]=4+4 y=${n[1]} eval 'echo $y'`, "8\n"},
		{"seen by a function", `n[1]=4+4 y=${n[1]} f`, "y=8\n"},
		{"seen whole", `n[1]=4+4 y="${n[*]}" :; echo $y`, "1 8 3\n"},
		{"seen by a declaration", `n[1]=4+4 typeset y=${n[1]}; echo $y`, "8\n"},
		{"seen by a program", `n[1]=4+4 y=${n[1]} /usr/bin/printenv y`, "8\n"},
		{"an upper-case array", `typeset -ua u=(a b c); u[1]=q y=${u[1]} eval 'echo $y'`, "Q\n"},
		{"a table's element", `typeset -iA h=([a]=1); h[a]=3+3 y=${h[a]} eval 'echo $y'`, "6\n"},
		{"evaluated once", `i=0; n[1]=i++ y=$i:${n[1]} eval 'echo $y'; echo $i`, "1:0\n1\n"},
		{"evaluated once for a program", `i=0; n[1]=i++ y=$i:${n[1]} /usr/bin/printenv y; echo $i`, "1:0\n0\n"},
		{"traced", `set -x; n[1]=4+4 y=${n[1]} :; set +x`, "+ n[1]=4+4\n+ y=8\n+ :\n"},
		{
			"a value the letters refuse, traced", `set -x; a=1 n[1]=1+ :; echo after`,
			"+ a=1\nksh: line 2: 1+: more tokens expected\n",
		},

		// The controls.
		{"a regular builtin puts it back", `n[1]=4+4 true; typeset -p n`, "typeset -a -i n=(1 2 3)\n"},
		{"a function-form call puts it back", `n[1]=4+4 g >/dev/null; typeset -p n`, "typeset -a -i n=(1 2 3)\n"},
		{"a function-form call's cell", `n[1]=4+4 y=${n[1]} g`, "y=4+4\n"},
		{"a whole name is made plain", `typeset -i x=2; x=3+4 :; typeset -p x`, "x=3+4\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), setup+c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
