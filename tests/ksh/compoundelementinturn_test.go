// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration's array-literal operand holding a compound body as an element
// is stored whole at its turn among the operands, and traced as the element
// writes it performs, in order, a compound element as its member lines alone.
// Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`) from script files and
// `-c`, five runs each, where this shell performed the bodies after the
// utility and traced each compound element as an empty one (#8094). See
// interp/compoundelementinturn.go.
func TestACompoundElementLiteralIsStoredAtItsTurn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		// The issue's rows.
		{"a later scalar reads the member", `typeset -A m=([k]=(a=1)) y=${m[k].a}; echo "y=$y"`, "y=1\n"},
		{"the trace", `set -x; typeset -A m=([k]=(a=1)) y=1`, "+ m[k].a=1\n+ y=1\n+ typeset -A m y\n"},
		// The element writes in written order, a compound one by its members.
		{
			"a word element first",
			`set -x; typeset -A m=([j]=v [k]=(a=1)) y=${m[k].a}${m[j]}`,
			"+ m[j]=v\n+ m[k].a=1\n+ y=1v\n+ typeset -A m y\n",
		},
		{
			"a word element last",
			`set -x; typeset -A m=([k]=(a=1) [j]=v) y=1`,
			"+ m[k].a=1\n+ m[j]=v\n+ y=1\n+ typeset -A m y\n",
		},
		{
			"an indexed literal",
			`set -x; typeset -a a=([1]=(p=1) [2]=v) y=${a[1].p}${a[2]}`,
			"+ a[1].p=1\n+ a[2]=v\n+ y=1v\n+ typeset -a a y\n",
		},
		{
			"positions, words first",
			`set -x; typeset -a a=(x "y z" (p=1)) y=${a[2].p}`,
			"+ a[0]=x\n+ a[1]='y z'\n+ a[2].p=1\n+ y=1\n+ typeset -a a y\n",
		},
		{
			"positions, a compound first",
			`set -x; typeset a=((p=1) x) y=${a[0].p}${a[1]}`,
			"+ a[0].p=1\n+ a[1]=x\n+ y=1x\n+ typeset a y\n",
		},
		{
			"a nested body",
			`set -x; typeset -A m=([k]=(a=1 b=(c=2))) y=${m[k].b.c}`,
			"+ m[k].a=1\n+ m[k].b.c=2\n+ y=2\n+ typeset -A m y\n",
		},
		{
			"the substitutions in written order",
			`set -x; typeset -A m=([k]=(a=$(echo A))) x=$(echo X)`,
			"+ echo A\n+ m[k].a=A\n+ echo X\n+ x=X\n+ typeset -A m x\n",
		},
		{
			"a refused key ends it at the turn",
			`set -x; typeset -A m=([j]=v [*]=s [k]=(a=1)) y=1`,
			"+ m[j]=v\nksh: *: invalid subscript in assignment\n",
		},
		// The whole store, at the turn.
		{
			"the old elements are gone at the turn",
			`typeset -A t=([j]=old); typeset -A t=([k]=(a=1)) y=${t[j]}-${t[k].a}; echo "y=$y"; typeset -p t`,
			"y=-1\ntypeset -A t=([k]=(a=1))\n",
		},
		{"the members read the value of their turn", `x=0; typeset m=([0]=(a=$x)) x=5; echo "${m[0].a} $x"`, "0 5\n"},
		{"no container letter", `typeset m=([1]=(a=1)) y=${m[1].a}; echo "y=$y"; typeset -p m`, "y=1\ntypeset -A m=([1]=(a=1))\n"},
		{"export", `set -x; export m=([k]=(a=1)) y=${m[k].a}`, "+ m[k].a=1\n+ y=1\n+ export m y\n"},
		{"readonly", `set -x; readonly m=([k]=(a=1)) y=${m[k].a}`, "+ m[k].a=1\n+ y=1\n+ readonly m y\n"},
		{
			"a function's fresh local",
			`function f { typeset m=([k]=(a=1)) y=${m[k].a}; echo "y=$y"; }; f; typeset -p m; echo "[$y]"`,
			"y=1\n[]\n",
		},
		// The indexed letter on the line keeps the literal indexed.
		{"the indexed letter", `typeset -a a=(x (p=1)); typeset -p a`, "typeset -a a=(x (p=1))\n"},
		{"the indexed letter, a nested list", `typeset -a d=(x (1 2)); typeset -p d`, "typeset -a d=(x (1 2) )\n"},
		// The controls: a literal of words, still one line, and the retype
		// with no letter on the line.
		{"a literal of words", `set -x; typeset -a w=(x y) y=1`, "+ w=( x y )\n+ y=1\n+ typeset -a w y\n"},
		{"no letter retypes", `typeset b=(x (p=1)); typeset -p b`, "typeset -A b=([0]=x [1]=(p=1))\n"},
		{"a value letter still folds the words", `typeset -iA m=([j]=1+1 [k]=(a=1)); echo "${m[j]}"`, "2\n"},
		{"a letter earlier retypes", `typeset -a c; c=(x (p=1)); typeset -p c`, "typeset -A c=([0]=x [1]=(p=1))\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runKsh(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
