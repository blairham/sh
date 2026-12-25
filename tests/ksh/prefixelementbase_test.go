// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAnElementPrefixHandsAProgramItsArray pins #7669: an element write in
// front of a program hands the child the array's name, unexported as it is,
// with what the array reads as once the prefix is written. Measured
// 2026-12-25 on ksh93u+ 2012-08-01, `-c`.
//
// What the array reads as decides, not which element was written. The pairs
// hold the write fixed and move what element 0 holds, or hold the table fixed
// and move which element was written last.
func TestAnElementPrefixHandsAProgramItsArray(t *testing.T) {
	const pe = "/usr/bin/printenv"
	for _, c := range []struct{ name, src, want string }{
		{"element 1 written", `b=(x y z); b[1]=Z ` + pe + ` b; echo $?`, "x\n0\n"},
		{"element 0 written", `b=(x y z); b[0]=Z ` + pe + ` b; echo $?`, "Z\n0\n"},
		{"element 0 unset", `unset b; b[1]=Z ` + pe + ` b; echo $?`, "1\n"},
		{"element 0 empty", `b=("" y); b[1]=Z ` + pe + ` b; echo "[$?]"`, "\n[0]\n"},
		{"a scalar", `b=x; b[1]=Z ` + pe + ` b`, "x\n"},
		{"two entries", `b=(x y z); b[1]=Z b[0]=W ` + pe + ` b`, "W\n"},
		{"a scalar entry first", `b=(x y z); b=Q b[1]=Z ` + pe + ` b`, "Q\n"},
		{"through the letter", `typeset -u b=(x y); b[0]=q ` + pe + ` b`, "Q\n"},
		{"an append", `b=(x y z); b[0]+=Z ` + pe + ` b`, "xZ\n"},
		{"a table", `typeset -A h=([k]=v [j]=w); h[j]=Z ` + pe + ` h`, "Z\n"},
		{"a table, written last", `typeset -A h=([k]=v [j]=w); h[k]=Z h[j]=W ` + pe + ` h`, "W\n"},
		{"a table, the other order", `typeset -A h=([k]=v [j]=w); h[j]=W h[k]=Z ` + pe + ` h`, "Z\n"},
		{"a table, a new key", `typeset -A h=([k]=v); h[n]=Z ` + pe + ` h`, "Z\n"},
		{"an integer table", `typeset -Ai h=([k]=1); h[k]=3+4 ` + pe + ` h`, "7\n"},
		{"behind command", `b=(x y z); b[0]=W command ` + pe + ` b`, "W\n"},
		{"through a reference", `b=(x y z); typeset -n u=b[0]; u=Z ` + pe + ` b`, "Z\n"},
		{"through a reference to a table", `typeset -A h=([k]=v [j]=w); typeset -n u=h[j]; u=Z ` + pe + ` h`, "Z\n"},

		// Not the shell's afterwards: neither the export nor the write.
		{
			"nothing stays",
			`b=(x y z); b[1]=Z /usr/bin/true; typeset -p b; ` + pe + ` b; echo $?`,
			"typeset -a b=(x y z)\n1\n",
		},
		// And only a program's: a builtin or a function hands no child
		// anything for the entry.
		{"in front of :", `b=(x y z); b[1]=Z :; ` + pe + ` b; echo $?`, "1\n"},
		{"in front of a function", `b=(x y z); f() { ` + pe + ` b; echo $?; }; b[1]=Z f`, "1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKshWithTools(t, c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
