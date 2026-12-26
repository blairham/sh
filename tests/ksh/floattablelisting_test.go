// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAFloatTablesNewElementIsListedAtPrecisionZero pins #7668: an element a
// float table gains after its letter carries a precision of its own, 0,
// which `typeset -p` writes and a read does not. Measured 2026-12-25 on
// ksh93u+ 2012-08-01, `-c`.
//
// What decides is whether the element was standing when the letter arrived.
// The pairs hold one thing fixed each: the same literal before and after the
// letter, the same element store over a new key and over a key the literal
// placed, and the same store into a table and into an indexed array.
func TestAFloatTablesNewElementIsListedAtPrecisionZero(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{
			"an element store", `typeset -F2 -A m; m[a]=1.256; typeset -p m; echo ${m[a]}`,
			"typeset -A -F 2 m=([a]=1)\n1.26\n",
		},
		{"a whole number", `typeset -F2 -A m; m[a]=1+1; typeset -p m`, "typeset -A -F 2 m=([a]=2)\n"},
		{"a half, away from zero", `typeset -F2 -A m; m[a]=2.5; typeset -p m`, "typeset -A -F 2 m=([a]=3)\n"},
		{
			"rounded once, from every digit", `typeset -F2 -A m; m[a]=1.496; typeset -p m`,
			"typeset -A -F 2 m=([a]=1)\n",
		},
		{
			"-E", `typeset -E3 -A e; e[a]=1234.5; typeset -p e; echo ${e[a]}`,
			"typeset -A -E 3 e=([a]=1e+03)\n1.23e+03\n",
		},
		{"an arithmetic store", `typeset -F2 -A m; (( m[a]=1.256 )); typeset -p m`, "typeset -A -F 2 m=([a]=1)\n"},
		{
			"a special builtin's prefix", `typeset -F2 -A m; m[a]=1.256 :; typeset -p m`,
			"typeset -A -F 2 m=([a]=1)\n",
		},
		{
			"an append to the table", `typeset -F2 -A m=([a]=1); m+=([b]=2.5); typeset -p m`,
			"typeset -A -F 2 m=([a]=1.00 [b]=3)\n",
		},
		{
			"a subscripted declaration", `typeset -F2 -A m; typeset m[a]=1.256; typeset -p m`,
			"typeset -A -F 2 m=([a]=1)\n",
		},
		{
			"written again keeps its own", `typeset -F2 -A m; m[a]=1.256; m[a]=3.456; typeset -p m`,
			"typeset -A -F 2 m=([a]=3)\n",
		},

		// The letter arriving over what is there, the same literal each time.
		{
			"the letter after the literal", `typeset -A m=([a]=1.256); typeset -F2 m; typeset -p m`,
			"typeset -A -F 2 m=([a]=1.26)\n",
		},
		{
			"the letter with the literal", `typeset -F2 -A m=([a]=1.256); typeset -p m`,
			"typeset -A -F 2 m=([a]=1.26)\n",
		},
		{
			"the letter before the literal", `typeset -F2 -A m; typeset -A m=([a]=1.256); typeset -p m`,
			"typeset -A -F 2 m=([a]=1)\n",
		},
		{
			"the letter with a subscripted operand", `typeset -A m; typeset -F2 m[a]=1.256; typeset -p m`,
			"typeset -A -F 2 m=([a]=1.26)\n",
		},

		// A standing element keeps the name's precision when written again.
		{
			"a standing element written", `typeset -F2 -A m=([a]=1); m[a]=2.567; typeset -p m`,
			"typeset -A -F 2 m=([a]=2.57)\n",
		},
		{
			"a standing element declared", `typeset -F2 -A m=([a]=1); typeset m[a]=2.5; typeset -p m`,
			"typeset -A -F 2 m=([a]=2.50)\n",
		},

		// The controls: an indexed float array and an integer table.
		{"an indexed array", `typeset -F2 -a m; m[1]=1.256; typeset -p m`, "typeset -a -F 2 m=([1]=1.26)\n"},
		{"an integer table", `typeset -Ai m; m[a]=1+1; typeset -p m`, "typeset -A -i m=([a]=2)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
