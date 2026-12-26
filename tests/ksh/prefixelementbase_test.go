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

// TestAnArrayReachesNoChildWhereKsh93HandsNothing pins #7682: three routes
// on which an array went to a child that ksh93 hands nothing. Measured
// 2026-12-25 on ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin`, `-c`.
//
// Each group holds the array fixed and moves one thing. An exported array
// reaches a child as its element 0, so an unset element 0 is no entry. In
// front of `exec` it is the entry that decides and not the array: `b[0]=W`
// and `b=W` leave the same array behind and only the second is handed. And an
// append or an element write in front of a special builtin leaves the export
// attribute where it was, where an assignment takes it off.
func TestAnArrayReachesNoChildWhereKsh93HandsNothing(t *testing.T) {
	const pe = "/usr/bin/printenv"
	const st = `; echo "[$?]"`
	for _, c := range []struct{ name, src, want string }{
		// Element 0 decides what an exported array hands.
		{"exported", `b=(x y z); export b; ` + pe + ` b` + st, "x\n[0]\n"},
		{"exported, element 0 unset", `b=(x y z); unset "b[0]"; export b; ` + pe + ` b` + st, "[1]\n"},
		{"unset after the export", `b=(x y z); export b; unset "b[0]"; ` + pe + ` b` + st, "[1]\n"},
		{"element 0 unset, behind exec", `b=(x y z); unset "b[0]"; export b; (exec ` + pe + ` b)` + st, "[1]\n"},
		{
			"element 0 unset, an element prefix",
			`b=(x y z); unset "b[0]"; export b; b[1]=Z ` + pe + ` b` + st,
			"[1]\n",
		},
		// A `function g` call's element prefix makes the call's own `([1]=Z)`.
		{"a function-form call", `b=(x y z); function g { ` + pe + ` b` + st + `; }; b[1]=Z g`, "[1]\n"},
		{"a function-form call, element 0", `b=(x y z); function g { ` + pe + ` b` + st + `; }; b[0]=Z g`, "Z\n[0]\n"},
		{"a function-form call, a scalar", `b=(x y z); function g { ` + pe + ` b` + st + `; }; b=Q g`, "Q\n[0]\n"},
		// In front of exec, the entry decides.
		{"exec, element 1", `b=(x y z); (b[1]=Z exec ` + pe + ` b)` + st, "[1]\n"},
		{"exec, element 0", `b=(x y z); (b[0]=W exec ` + pe + ` b)` + st, "[1]\n"},
		{"exec, the same array by a scalar", `b=(x y z); (b=W exec ` + pe + ` b)` + st, "W\n[0]\n"},
		{"exec, a literal", `b=(x y z); (b=(p q) exec ` + pe + ` b)` + st, "[1]\n"},
		{"exec, a scalar and an element", `b=(x y z); (b[1]=Z b=Q exec ` + pe + ` b)` + st, "Q\n[0]\n"},
		{"exec, exported", `b=(x y z); export b; (b[1]=Z exec ` + pe + ` b)` + st, "x\n[0]\n"},
		{"exec, exported, element 0", `b=(x y z); export b; (b[0]=W exec ` + pe + ` b)` + st, "W\n[0]\n"},
		{"command exec", `b=(x y z); (b[0]=W command exec ` + pe + ` b)` + st, "[1]\n"},
		{"exec, a table", `typeset -A h=([k]=v); (h[k]=Z exec ` + pe + ` h)` + st, "[1]\n"},
		{"exec, and after", `b=(x y z); b[1]=Z exec; typeset -p b`, "typeset -a b=(x Z z)\n"},
		// And an append in front of exec, which this column alone withholds.
		{"exec, an append", `b=x; (b+=Q exec ` + pe + ` b)` + st, "[1]\n"},
		{"exec, an assignment", `b=x; (b=Q exec ` + pe + ` b)` + st, "Q\n[0]\n"},
		{"exec, an exported append", `export b=x; (b+=Q exec ` + pe + ` b)` + st, "xQ\n[0]\n"},
		{"exec -c, an append", `b=x; (b+=Q exec -c ` + pe + ` b)` + st, "[1]\n"},
		{"command, an append", `b=x; b+=Q command ` + pe + ` b` + st, "xQ\n[0]\n"},
		// The attribute an append or an element write leaves alone.
		{"an assignment takes the export off", `export b=x; b=Q :; ` + pe + ` b` + st, "[1]\n"},
		{"an append does not", `export b=x; b+=Q :; ` + pe + ` b` + st, "xQ\n[0]\n"},
		{"nor an element write", `b=(x y z); export b; b[1]=Z :; ` + pe + ` b` + st, "x\n[0]\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runKshWithTools(t, c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
