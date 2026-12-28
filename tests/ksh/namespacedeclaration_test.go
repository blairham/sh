// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration inside a namespace body declares the member, as an assignment
// there already did: its attributes, a valueless declaration, a reference and
// a compound all land under the namespace. Measured 2026-12-28 against ksh93u+
// 2012-08-01 (`/bin/ksh`), under `-c` and from a script file, five runs a row,
// every run identical. Here the attribute went to the plain name and the
// value to the member, and a reference or a compound made a global (#8042).
//
// The word written decides, not where the declaration runs: the pair is
// `typeset -n r=.sh.version` inside the body, taken as `.foo.r`, against
// `typeset -n .foo.r=.sh.version` outside it, which is not an identifier in
// both shells.
func TestADeclarationInANamespaceBodyDeclaresTheMember(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"the row", `namespace foo { typeset -i n; }; typeset -p .foo.n; echo "[${n+set}]"`, "typeset -i .foo.n\n[]\n", 0},
		{"an attribute with a value", `namespace foo { typeset -i n=3; n=n+1; echo "[$n]"; }; typeset -p .foo.n`, "[4]\ntypeset -i .foo.n=4\n", 0},
		{"a case attribute", `namespace foo { typeset -u s=ab; s=cd; echo "[$s]"; }; typeset -p .foo.s`, "[CD]\ntypeset -u .foo.s=CD\n", 0},
		{"a valueless attribute then a value", `namespace foo { typeset -i n; n=2+3; }; echo "[${.foo.n}] [${n-unset}]"`, "[5] [unset]\n", 0},
		{"a compound", `namespace foo { c=(x=1); }; echo "[${.foo.c.x}] [${c.x-unset}]"`, "[1] [unset]\n", 0},
		{"a nested compound", `namespace foo { c=(x=1 y=(z=2)); }; echo "[${.foo}]"`, "[c c.x c.y c.y.z]\n", 0},
		{"a reference", `namespace foo { typeset -n r=a; a=4; echo "[$r]"; }; typeset -p .foo.r; echo "[${r-unset}]"`, "[4]\ntypeset -n .foo.r=.foo.a\n[unset]\n", 0},
		{"a reference to a global", `x=5; namespace foo { typeset -n r=x; echo "[$r]"; }; typeset -p .foo.r`, "[5]\ntypeset -n .foo.r=x\n", 0},
		{"a reference to a member over a global", `x=5; namespace foo { x=6; typeset -n r=x; echo "[$r]"; }; typeset -p .foo.r`, "[6]\ntypeset -n .foo.r=.foo.x\n", 0},
		{"a declared global counts", `typeset -i x; namespace foo { typeset -n r=x; }; typeset -p .foo.r`, "typeset -n .foo.r=x\n", 0},
		{"a function does not", `function x { :; }; namespace foo { typeset -n r=x; }; typeset -p .foo.r`, "typeset -n .foo.r=.foo.x\n", 0},
		{"a dotted target stays", `namespace foo { typeset -n r=.sh.version; }; typeset -p .foo.r`, "typeset -n .foo.r=.sh.version\n", 0},
		{"aimed by assignment", `namespace foo { typeset -n r; r=x; x=3; echo "[$r]"; }; typeset -p .foo.r`, "[3]\ntypeset -n .foo.r=.foo.x\n", 0},
		{"aimed by assignment at a global", `x=5; namespace foo { typeset -n r; r=x; echo "[$r]"; }; typeset -p .foo.r`, "[5]\ntypeset -n .foo.r=x\n", 0},
		{"used unaimed in the body", `namespace foo { typeset -n r; echo "[$r]"; echo st=$?; }`, "p.sh: line 1: r: no reference name\n", 1},
		{"its path reads the target's name", `namespace foo { typeset -n r=a; a=1; echo "[${.foo.r}] [$r]"; }; echo "[${.foo.r}] [${#.foo.r}]"; typeset -n q=.foo.r; echo "[$q]"`, "[a] [1]\n[.foo.a] [6]\n[1]\n", 0},
		{"its path unaimed is empty", `namespace foo { typeset -n r; }; echo "[${.foo.r}] [${.foo.r+set}]"; echo st=$?`, "[] []\nst=0\n", 0},
		{"unset by its path", `namespace foo { typeset -n r; }; unset .foo.r; echo st=$?; typeset -p .foo.r`, "st=0\n", 0},
		{"listed", `namespace foo { typeset -i n; typeset -n r=a; a=1; }; echo "[${.foo}]"`, "[a n r]\n", 0},
		{"the pair: written dotted", `namespace foo { :; }; typeset -n .foo.r=.sh.version; echo st=$?`, "p.sh: line 1: .foo.r=.sh.version: is not an identifier\n", 1},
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
