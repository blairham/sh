// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAPrefixThroughAnElementReferenceIsSeenBehindIt pins #7592: an entry
// written through a reference aimed at an element is seen by the entries
// behind it, as the element it writes, on every route whose store goes
// through the reference. Measured 2026-12-25 on ksh93u+ 2012-08-01, `-c`.
//
// What decides is whether the route's store reaches the reference: holding
// the reference fixed, a regular builtin and a `function`-form call make the
// prefix a cell of their own and read the element unwritten. A reference at a
// character of a string is left as it was. See
// interp/prefixelementreference.go.
func TestAPrefixThroughAnElementReferenceIsSeenBehindIt(t *testing.T) {
	const setup = "f() { echo \"y=$y\"; }; function g { echo \"y=$y\"; }\n" +
		"b=(x y z); typeset -A a=([k]=v); typeset -n u=b[1] w='a[k]'\n"
	for _, c := range []struct{ name, src, want string }{
		{"a POSIX-form function", `u=Z y=${b[1]} f`, "y=Z\n"},
		{"read through the reference", `u=Z y=$u eval 'echo $y'`, "Z\n"},
		{"a program", `u=Z y="${b[*]}" /usr/bin/printenv y`, "x Z z\n"},
		{"command handing over a program", `u=Z y=${b[1]} command /usr/bin/printenv y`, "Z\n"},
		{"a special builtin", `u=Z y=${b[1]} :; echo $y ${b[*]}`, "Z x Z z\n"},
		{"command in front of eval", `u=Z y=${b[1]} command eval 'echo $y'`, "Z\n"},
		{"a declaration's operand", `u=Z typeset y=${b[1]}; echo $y`, "Z\n"},
		{"a table's element", `w=Z y=${a[k]} eval 'echo $y'`, "Z\n"},
		{"an append", `u+=Z y=${b[1]} eval 'echo $y'`, "yZ\n"},
		{"an append to a program", `u+=Z y=${b[1]} /usr/bin/printenv y`, "yZ\n"},
		{"an append to a table's element", `w+=Z y=${a[k]} eval 'echo $y'`, "vZ\n"},
		{"past the end", `typeset -n p=b[5]; p=Z y="${b[*]}" eval 'echo $y'`, "x y z Z\n"},
		{"a subscript settled when aimed", `i=1; typeset -n p='b[i]'; i=2; p=Z y="${b[*]}" eval 'echo $y'`, "x Z z\n"},
		{"a negative subscript", `typeset -n p=b[-1]; p=Z y="${b[*]}" eval 'echo $y'`, "x y Z\n"},
		{
			"traced in front of a program", `set -x; u=Z y=${b[1]} /usr/bin/printenv y`,
			"+ /usr/bin/printenv y\n+ b[1]=Z\n+ y=Z\nZ\n",
		},

		// The controls: a cell of the command's own, and a character.
		{"a regular builtin", `u=Z y=${b[1]} command true; echo $y`, "\n"},
		{"a function-form call", `u=Z y=${b[1]} g`, "y=y\n"},
		{"a character of a string", `s=abc; typeset -n p=s[1]; p=Z y=$s eval 'echo $y'`, "abc\n"},
		{"the program's array afterwards", `u=Z y=${b[1]} /usr/bin/true; echo ${b[*]}`, "x y z\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), setup+c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
