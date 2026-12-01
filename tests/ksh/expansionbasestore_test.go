// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAnExpansionStoreAtTheBaseOfNoArrayIsAScalarStore: `${a[0]=x}` on a name
// holding no array, or an array that has never had an element, stores the
// whole name as a scalar, so it lists as `a=x` — or `typeset -a a=x` under a
// declared `-a` — where a plain `a[0]=x` lists an array (#7212). Measured
// 2026-12-01 on ksh93u+ 2012-08-01, `-c`, every row. See
// interp.Semantics.ExpansionStoreAtTheBaseOfNoArrayIsAScalarStore.
func TestAnExpansionStoreAtTheBaseOfNoArrayIsAScalarStore(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		// The issue's own rows.
		{"=", `unset a; : ${a[0]=x}; typeset -p a`, "a=x\n"},
		{":=", `unset a; : ${a[0]:=x}; typeset -p a`, "a=x\n"},
		{"an unset subscript", `unset a; : ${a[k]=x}; typeset -p a`, "a=x\n"},
		{"a declared array", `typeset -a a; : ${a[0]=x}; typeset -p a`, "typeset -a a=x\n"},
		{"a declared array, :=", `typeset -a a; : ${a[0]:=x}; typeset -p a`, "typeset -a a=x\n"},

		{"a computed subscript", `unset a; i=0; : ${a[i]=x}; typeset -p a`, "a=x\n"},
		{"over an empty scalar", `a=; : ${a[0]:=x}; typeset -p a`, "a=x\n"},
		{"an emptied declaration", `typeset -a a=(); : ${a[0]=x}; typeset -p a`, "typeset -a a=x\n"},
		{"in a function body", `function f { typeset -a a; : ${a[0]=x}; typeset -p a; }; f`, "typeset -a a=x\n"},
		{"a scalar append after", `unset a; : ${a[0]=x}; a+=y; typeset -p a`, "a=xy\n"},
		{"the value substituted", `unset a; echo "<${a[0]=x}>"`, "<x>\n"},
		{"read as an array", `unset a; : ${a[0]=x}; echo ${a[0]} $a ${#a[@]} ${!a[@]}`, "x x 1 0\n"},

		// The controls. A plain element store lists an array, an array write
		// afterwards makes it one, and an array that once held an element is
		// written at the element.
		{"a plain store", `unset a; a[0]=x; typeset -p a`, "typeset -a a=(x)\n"},
		{"an element after", `unset a; : ${a[0]=x}; a[1]=y; typeset -p a`, "typeset -a a=(x y)\n"},
		{"an append after", `typeset -a a=(); : ${a[0]:=x}; a+=(y); typeset -p a`, "typeset -a a=(x y)\n"},
		{"held an element", `typeset -a a; a[0]=; : ${a[0]:=x}; typeset -p a`, "typeset -a a=(x)\n"},
		{"held an element and lost it", `unset a; a[1]=y; unset 'a[1]'; : ${a[0]:=x}; typeset -p a`, "typeset -a a=(x)\n"},
		{"beside an element", `typeset -a a=([3]=p); : ${a[0]:=x}; typeset -p a`, "typeset -a a=([0]=x [3]=p)\n"},
		{"past the base", `typeset -a a=([3]=p); : ${a[1]:=x}; typeset -p a`, "typeset -a a=([1]=x [3]=p)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}
