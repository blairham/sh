// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration inside a compound body traces like the same declaration at
// command position, its operands moved into the compound's namespace: each
// assignment on a line of its own, in written order, then the declaration's
// line. Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`) from script
// files and `-c`, five runs each, where this shell wrote neither (#8095). See
// interp/compoundbodytrace.go.
func TestADeclarationInACompoundBodyTraces(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		// The issue's row.
		{"the integer letter", `set -x; typeset c=(typeset -i n=1+1)`, "+ c.n=1+1\n+ typeset -i c.n\n+ typeset c\n"},
		{"no letter", `set -x; typeset c=(typeset n=1)`, "+ c.n=1\n+ typeset c.n\n+ typeset c\n"},
		{
			"two operands",
			`set -x; typeset c=(typeset -i n=1+1 m=2)`,
			"+ c.n=1+1\n+ c.m=2\n+ typeset -i c.n c.m\n+ typeset c\n",
		},
		{
			"among the members",
			`set -x; typeset c=(a=1; typeset -i n=2; b=3)`,
			"+ c.a=1\n+ c.n=2\n+ typeset -i c.n\n+ c.b=3\n+ typeset c\n",
		},
		{"a name alone", `set -x; typeset c=(typeset -i n)`, "+ typeset -i c.n\n+ typeset c\n"},
		{"the value as it expanded", `set -x; typeset c=(typeset -i n=$(echo 4))`, "+ echo 4\n+ c.n=4\n+ typeset -i c.n\n+ typeset c\n"},
		{"a quoted value", `set -x; typeset c=(typeset n="a b")`, "+ c.n='a b'\n+ typeset c.n\n+ typeset c\n"},
		{"an empty value", `set -x; typeset c=(typeset n=)`, "+ c.n=''\n+ typeset c.n\n+ typeset c\n"},
		// The other spellings of the command word, as they trace at command
		// position.
		{"integer", `set -x; typeset c=(integer n=5)`, "+ c.n=5\n+ typeset -li c.n\n+ typeset c\n"},
		{"float", `set -x; typeset c=(float f=1)`, "+ c.f=1\n+ typeset -lE c.f\n+ typeset c\n"},
		{"readonly", `set -x; typeset c=(readonly n=1)`, "+ c.n=1\n+ readonly c.n\n+ typeset c\n"},
		{"a width letter", `set -x; typeset c=(typeset -L3 n=abcd)`, "+ c.n=abcd\n+ typeset -L3 c.n\n+ typeset c\n"},
		// Array operands, in written order among the scalars.
		{
			"an indexed array",
			`set -x; typeset c=(typeset -a arr=($((1+1)) b))`,
			"+ c.arr=( 2 b )\n+ typeset -a c.arr\n+ typeset c\n",
		},
		{
			"an array before a scalar",
			`set -x; typeset c=(typeset -a arr=(1 2) x=1)`,
			"+ c.arr=( 1 2 )\n+ c.x=1\n+ typeset -a c.arr c.x\n+ typeset c\n",
		},
		{
			"a table",
			`set -x; typeset c=(typeset -A m=([a]=1 [b]=2))`,
			"+ c.m[a]=1\n+ c.m[b]=2\n+ typeset -A c.m\n+ typeset c\n",
		},
		// A nested compound writes its members first, as at command position.
		{"a nested compound", `set -x; typeset c=(typeset -C d=(a=1))`, "+ c.d.a=1\n+ typeset -C c.d\n+ typeset c\n"},
		{"inside a nested body", `set -x; typeset c=(d=(typeset -i n=1))`, "+ c.d.n=1\n+ typeset -i c.d.n\n+ typeset c\n"},
		// Without a declaration around it, and with an append.
		{"a plain assignment", `set -x; c=(typeset -i n=1+1)`, "+ c.n=1+1\n+ typeset -i c.n\n"},
		{
			"an append",
			`set -x; c=(typeset -i n=1+1); c+=(typeset m=2)`,
			"+ c.n=1+1\n+ typeset -i c.n\n+ c.m=2\n+ typeset c.m\n",
		},
		{
			"another operand behind it",
			`set -x; typeset c=(typeset -i n=1) x=2`,
			"+ c.n=1\n+ typeset -i c.n\n+ x=2\n+ typeset c x\n",
		},
		// The values are the ones the trace says, traced or not.
		{
			"the store",
			`set -x; typeset c=(typeset -a arr=($((1+1)) b) x=1); set +x; echo "${c.arr[1]} ${c.x}"`,
			"+ c.arr=( 2 b )\n+ c.x=1\n+ typeset -a c.arr c.x\n+ typeset c\nb 1\n",
		},
		// The controls: the body's bare assignments were traced already, and
		// nothing is written untraced.
		{"bare members", `set -x; typeset c=(a=1 b=2)`, "+ c.a=1\n+ c.b=2\n+ typeset c\n"},
		{"untraced", `typeset c=(typeset -i n=1+1 m=2); echo "${c.n} ${c.m}"`, "2 2\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runKsh(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
