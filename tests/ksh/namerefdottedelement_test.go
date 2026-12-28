// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A reference aimed at one element of an array whose name is dotted reaches
// that element, as one aimed at an element of an undotted array does.
// Measured 2026-12-28 against ksh93u+ 2012-08-01 (`/bin/ksh`), under `-c` and
// from a script file, five runs a row, every run identical. Here the
// reference was taken and then read empty and wrote nowhere (#8028).
//
// Whether the base is dotted does not decide: the pair is `t=.sh.q[1]`
// against `t=q[1]`, which read the same element in both shells.
func TestAReferenceReachesAnElementOfADottedArray(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"the row", `.sh.q=(a b c); typeset -n t=.sh.q[0]; echo "[$t]"`, "[a]\n", 0},
		{"the last element", `.sh.q=(a b c); typeset -n t=.sh.q[2]; echo "[$t]"`, "[c]\n", 0},
		{"a write", `.sh.q=(a b c); typeset -n t=.sh.q[1]; t=Z; echo "[${.sh.q[@]}]"`, "[a Z c]\n", 0},
		{"a namespace member", `namespace foo { q=(a b); }; typeset -n t=.foo.q[1]; echo "[$t]"`, "[b]\n", 0},
		{"a compound member", `zz=(q=(a b)); typeset -n t=zz.q[1]; echo "[$t]"`, "[b]\n", 0},
		{"a table", `typeset -A .sh.m=([k]=v); typeset -n t=.sh.m[k]; echo "[$t]"`, "[v]\n", 0},
		{"the length", `.sh.q=(a b c); typeset -n t=.sh.q[0]; echo "[${t}] [${#t}]"`, "[a] [1]\n", 0},
		{"aimed by assignment", `.sh.q=(a b c); typeset -n t; t=.sh.q[0]; echo "[$t]"`, "[a]\n", 0},
		{"past the end", `.sh.q=(a b c); typeset -n t=.sh.q[5]; echo "[$t]"; t=x; echo "[${.sh.q[5]}]"`, "[]\n[x]\n", 0},
		{"an arithmetic subscript", `.sh.q=(a b c); i=1; typeset -n t=.sh.q[i]; echo "[$t]"`, "[b]\n", 0},
		{"arithmetic reads the element", `.sh.q=(a b c); typeset -n t=.sh.q[0]; echo $((t))`, "p.sh: line 1: a: parameter not set\n", 1},
		{"the pair: an undotted array", `q=(a b c); typeset -n t=q[1]; echo "[$t]"`, "[b]\n", 0},
		{"unset already reached it", `.sh.q=(a b c); typeset -n t=.sh.q[0]; unset t; echo "[${.sh.q[@]}]"`, "[b c]\n", 0},
		{"no parent is still refused", `.foo.q=(a b); typeset -n t=.foo.q[1]; echo "[$t]"`, "p.sh: line 1: .foo.q: no parent\n", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, st := runKshFile(t, c.src+"\n")
			if got != c.want || st != c.status {
				t.Errorf("got %q at %d, want %q at %d", got, st, c.want, c.status)
			}
		})
	}
}
