// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A namespace's own name reads as the names of the members its blocks made,
// sorted in byte order and joined by a space, and it is set once a block for
// it has run. Measured 2026-12-28 against ksh93u+ 2012-08-01 (`/bin/ksh`),
// under `-c` and from a script file, five runs a row, every run identical.
// This shell read it as an unset name (#8027).
//
// Whether a namespace body made the name decides: the pair is `.foo.b=2`
// written after the block, which is not listed, against `b=2` written inside
// one, which is.
func TestANamespaceReadsAsItsMembers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, src, want string
		status          int
	}{
		{"the row", `namespace foo { a=1; b=2; }; echo "[${.foo}]"`, "[a b]\n", 0},
		{"through a reference", `namespace foo { a=1; b=2; }; typeset -n x=.foo; echo "[$x]"`, "[a b]\n", 0},
		{"through a reference aimed later", `namespace foo { a=1; }; typeset -n x; x=.foo; echo "[$x]"`, "[a]\n", 0},
		{"sorted", `namespace foo { b=2; a=1; }; echo "[${.foo}]"`, "[a b]\n", 0},
		{"in byte order", `namespace foo { B=1; a=2; _c=3; Z=4; }; echo "[${.foo}]"`, "[B Z _c a]\n", 0},
		{"the length is the text's", `namespace foo { a=1; bb=2; }; echo "[${#.foo}]"`, "[4]\n", 0},
		{"set to -v", `namespace foo { a=1; }; [[ -v .foo ]]; echo $?`, "0\n", 0},
		{"set to the operators", `namespace foo { a=1; }; echo "[${.foo:-dflt}] [${.foo+set}]"`, "[a] [set]\n", 0},
		{"set with no members", `namespace foo { :; }; echo "[${.foo+set}] [${.foo}]"`, "[set] []\n", 0},
		{"set after its members are unset", `namespace foo { a=1; }; unset .foo.a; echo "[${.foo+set}] [${.foo}]"`, "[set] []\n", 0},
		{"listed again once it holds something", `namespace foo { a=1; }; unset .foo.a; .foo.a=2; echo "[${.foo}]"`, "[a]\n", 0},
		{"arrays and tables", `namespace foo { a=(1 2); typeset -A m=([k]=v); }; echo "[${.foo}]"`, "[a m]\n", 0},
		{"read and for", `namespace foo { read q <<< hi; for v in 1; do :; done; }; echo "[${.foo}]"`, "[q v]\n", 0},
		{"a bare declaration with no value does not count", `namespace foo { typeset n; m=1; }; echo "[${.foo}]"`, "[m]\n", 0},
		{"nor on a plain line beside a value", `namespace foo { typeset n=3 k; }; echo "[${.foo}]"`, "[n]\n", 0},
		{"a letter makes it count", `namespace foo { typeset -i n; typeset -r q; typeset -x e; typeset -F f; typeset -L3 w; }; echo "[${.foo}]"`, "[e f n q w]\n", 0},
		{"no functions", `namespace foo { a=1; function g { :; }; }; echo "[${.foo}]"`, "[a]\n", 0},
		{"no nested namespace", `namespace foo { namespace in { q=1; }; a=1; }; echo "[${.foo}]"`, "[a]\n", 0},
		{"two blocks", `namespace foo { a=1; }; namespace foo { b=1; }; echo "[${.foo}]"`, "[a b]\n", 0},
		{"the pair: a member written outside", `namespace foo { a=1; }; .foo.b=2; echo "[${.foo}]"`, "[a]\n", 0},
		{"nor declared outside", `namespace foo { a=1; }; typeset -i .foo.z; echo "[${.foo}]"`, "[a]\n", 0},
		{"a subshell's block stays in it", `namespace foo { a=1; }; (namespace foo { b=1; }); echo "[${.foo}]"`, "[a]\n", 0},
		{"set -u", `namespace foo { x=1; }; set -u; echo "[${.foo}]"`, "[x]\n", 0},
		{"no namespace", `echo "[${.nosuch}] [${.nosuch+set}]"`, "[] []\n", 0},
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
