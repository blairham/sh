// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAFloatArraysElementsGoThroughTheLetter pins #7651: an element of an
// array carrying a float letter is written through it, as an integer array's
// is, on every route that writes one — a literal, an element store, an
// append, an arithmetic store and a prefix entry — and the letter arriving
// over a standing array rewrites the elements already there. Measured
// 2026-12-25 on ksh93u+ 2012-08-01, `-c`.
//
// What decides is the letter on the name: holding the route fixed, the same
// element store into an array with no float letter keeps the text, which is
// the control row of each pair. `-E` writes through `%g`, so `1` stays `1`
// and only a value the precision shortens changes.
func TestAFloatArraysElementsGoThroughTheLetter(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"a literal", `typeset -F2 -a fl=(1 2+2 x); typeset -p fl`, "typeset -a -F 2 fl=(1.00 4.00 0.00)\n"},
		{"a literal without -a", `typeset -F2 fl=(1 2 3); typeset -p fl`, "typeset -a -F 2 fl=(1.00 2.00 3.00)\n"},
		{"no precision", `typeset -F -a fl=(1 2); typeset -p fl`, "typeset -a -F fl=(1.0000000000 2.0000000000)\n"},
		{"an element store", `typeset -F2 -a fl; fl[0]=1.5; echo ${fl[0]}`, "1.50\n"},
		{"an element store, no letter", `typeset -a fl; fl[0]=1.5; echo ${fl[0]}`, "1.5\n"},
		{"an element store past the end", `typeset -F -a fl; fl[2]=1/3; typeset -p fl`, "typeset -a -F fl=([2]=0.0000000000)\n"},
		{"an empty element", `typeset -F2 -a fl=(1 2 3); fl[1]=; typeset -p fl`, "typeset -a -F 2 fl=(1.00 0.00 3.00)\n"},
		{"an append to the array", `typeset -F2 -a fl=(1); fl+=(4 5); typeset -p fl`, "typeset -a -F 2 fl=(1.00 4.00 5.00)\n"},
		{"an append to an element", `typeset -F2 -a fl=(1 2); fl[1]+=2; typeset -p fl`, "typeset -a -F 2 fl=(1.00 4.00)\n"},
		{"an arithmetic store", `typeset -F2 -a fl=(1 2); (( fl[1] = 7 )); typeset -p fl`, "typeset -a -F 2 fl=(1.00 7.00)\n"},
		{"-E", `typeset -E3 -a fl=(1 2 1234.5); typeset -p fl`, "typeset -a -E 3 fl=(1 2 1.23e+03)\n"},
		{"-E, an element store", `typeset -E3 -a fl; fl[1]=1234.5; typeset -p fl`, "typeset -a -E 3 fl=([1]=1.23e+03)\n"},

		// A prefix entry, kept by a special builtin and put back by a regular
		// one — put back through the letter either way.
		{"a special builtin's prefix", `typeset -F2 -a fl=(1 2 3); fl[1]=1.5 :; typeset -p fl`, "typeset -a -F 2 fl=(1.00 1.50 3.00)\n"},
		{"a regular builtin's prefix", `typeset -F2 -a fl=(1 2 3); fl[1]=1.5 true; typeset -p fl`, "typeset -a -F 2 fl=(1.00 2.00 3.00)\n"},
		{"seen by the command", `typeset -F2 -a fl=(1 2); fl[1]=1.5 eval 'echo ${fl[1]}'`, "1.50\n"},

		// The letter arriving over a standing array.
		{"-F arriving", `a=(1 2); typeset -F2 a; echo ${a[*]}`, "1.00 2.00\n"},
		{"-F arriving with a value", `a=(1 2); typeset -F2 a=5; typeset -p a`, "typeset -a -F 2 a=(5.00 2.00)\n"},
		{"-F arriving over a table", `typeset -A m=([a]=1); typeset -F2 m; typeset -p m`, "typeset -A -F 2 m=([a]=1.00)\n"},
		{"-E arriving", `a=(1 1234.5); typeset -E3 a; typeset -p a`, "typeset -a -E 3 a=(1 1.23e+03)\n"},
		{"a width arriving", `typeset -a n=(abcd efgh); typeset -L3 n; typeset -p n`, "typeset -a -L 3 n=(abc efg)\n"},
		{"a letter with nothing to say", `a=(1 2); typeset -x a; typeset -p a`, "typeset -x -a a=(1 2)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
