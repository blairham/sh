// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAPrefixThatIsTheCommandsOwnCellFollowsNoReference pins #7650: an
// assignment prefix over a name reference, in front of a regular builtin or a
// `function`-form call, is a cell of the command's own on the reference's
// name, and no write reaches the target. In front of a program, a reference
// aimed at an element hands the child nothing. Measured 2026-12-25 on ksh93u+
// 2012-08-01, `-c`.
//
// What decides is the route. Each pair holds the reference and the value
// fixed and changes only the command: `read` against `eval 'read …'`, `true`
// against `:`, a `function`-form call against a POSIX-form one.
func TestAPrefixThatIsTheCommandsOwnCellFollowsNoReference(t *testing.T) {
	const arr = "b=(x y z); typeset -n u=b[1]\n"
	const scalar = "b=x; typeset -n u=b\n"
	for _, c := range []struct{ name, src, want string }{
		// A regular builtin.
		{"read does not see IFS written", `typeset -n u=IFS; u=, read a b <<< "p,q"; echo "a=$a"`, "a=p,q\n"},
		{"eval does", `typeset -n u=IFS; u=, eval 'read a b <<< "p,q"'; echo "a=$a"`, "a=p\n"},
		{"an append starts from nothing", `typeset -n u=IFS; IFS=:; u+=, read a b <<< "p,q"; echo "a=$a"`, "a=p,q\n"},
		{"an element is left unwritten", arr + `u=Z true; echo ${b[*]} $u`, "x y z y\n"},
		{"and through command", arr + `u=Z command true; echo ${b[*]}`, "x y z\n"},
		{"a special builtin writes it", arr + `u=Z :; echo ${b[*]}`, "x Z z\n"},
		{"the reference comes back", scalar + `u=Z true; typeset -p u b`, "typeset -n u=b\nb=x\n"},

		// A function-form call.
		{"the call's own cell", scalar + `function g { typeset -p u; echo "b=$b"; }; u=Z g; echo $b`, "typeset -x u=Z\nb=x\nx\n"},
		{"the entries behind read the target unwritten", scalar + `function g { echo "y=$y"; }; u=Z y=$b g`, "y=x\n"},
		{"and the cell written", scalar + `function g { echo "y=$y"; }; u=Z y=$u g`, "y=Z\n"},
		{"an append in front of the call", scalar + `function g { echo "b=$b"; typeset -p u; }; u+=Z g`, "b=x\ntypeset -x u=Z\n"},
		{"a POSIX-form call writes the target", scalar + `f() { echo "y=$y b=$b"; }; u=Z y=$b f; echo $b`, "y=Z b=Z\nZ\n"},

		// A program.
		{"an element reference hands the child nothing", arr + `u=Z /usr/bin/printenv u; echo st=$?`, "st=1\n"},
		{"the entries behind read the element", arr + `u=Z y=${b[1]} /usr/bin/printenv y`, "Z\n"},
		{"a scalar reference hands it the target", scalar + `u=Z /usr/bin/printenv b`, "Z\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
