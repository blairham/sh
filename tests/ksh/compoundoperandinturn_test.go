// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration's compound operand is performed whole at its turn among the
// operands: its substitutions run, its members land and its trace lines are
// written before the next operand's word is expanded, in the cell the
// declaration makes. Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`)
// from script files and `-c`, five runs each, where this shell performed the
// compound only after the utility (#8074). See
// interp/compoundoperandinturn.go.
func TestACompoundOperandIsPerformedAtItsTurn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		// The issue's rows.
		{"the substitutions in written order", `typeset c=(a=$(echo S1 >&2)) x=$(echo S2 >&2)`, "S1\nS2\n"},
		{"a later scalar reads the member", `typeset c2=(a=1) y=${c2.a}; echo "y=$y"`, "y=1\n"},
		{
			"a function's local, made at the turn",
			`d=(a=9); function f { typeset d=(a=2) w=${d.a}; echo "w=$w"; }; f; echo "g=${d.a}"`,
			"w=2\ng=9\n",
		},
		{
			"the trace",
			`set -x; typeset c=(a=1) x=1`,
			"+ c.a=1\n+ x=1\n+ typeset c x\n",
		},
		{
			"the trace, a compound last",
			`set -x; typeset c=(a=$(echo S1)) x=$(echo S2) d=(b=1)`,
			"+ echo S1\n+ c.a=S1\n+ echo S2\n+ x=S2\n+ d.b=1\n+ typeset c x d\n",
		},
		// The whole store, not only the members: the old ones are gone at
		// the turn, and the member values were expanded there.
		{
			"the old members are gone at the turn",
			`c=(z=9); typeset c=(a=1) y=${c.z}-${c.a}; echo "y=$y"`,
			"y=-1\n",
		},
		{"the members read the value of their turn", `x=0; typeset c=(a=$x) x=5; echo "${c.a} $x"`, "0 5\n"},
		{"a nested body", `typeset c=(a=1 b=(x=2)) y=${c.b.x}; echo "y=$y"`, "y=2\n"},
		{"an element's body", `typeset c[1]=(a=1) y=${c[1].a}; echo "y=$y"`, "y=1\n"},
		{
			"a POSIX-form function's compound",
			`f() { typeset c=(a=2) w=${c.a}; echo "w=$w"; }; c=(a=9); f; echo "out=${c.a}"`,
			"w=2\nout=2\n",
		},
		{
			"a function's local behind command",
			`function f { command typeset c=(a=1) y=${c.a}; echo "y=$y"; }; c=(a=G); f; echo "${c.a}"`,
			"y=1\nG\n",
		},
		// The container letter is the declaration's, taken at the turn.
		{"a table letter", `typeset -A n=(p=1) z=${n[0].p}; echo "z=$z"`, "z=1\n"},
		{
			"a table letter in a function",
			`function f { typeset -A m=(p=1) z=${m[0].p}; echo "z=$z"; }; m=(q=G); f; echo "${m.q}"`,
			"z=1\nG\n",
		},
		// A freeze over a name holding nothing lets the body through, at its
		// turn as before (interp/frozencompoundbody.go).
		{"a freeze over nothing", `readonly c; typeset c=(a=1) y=${c.a}; echo "y=$y st=$?"`, "y=1 st=0\n"},
		{
			"a freeze over nothing, traced",
			`readonly c; set -x; typeset c=(a=1) y=1`,
			"+ c.a=1\n+ y=1\n+ typeset c y\n",
		},
		// The letters that wait for the utility do not hold the members back.
		{"the readonly letter", `typeset -r c=(a=1) y=${c.a}; echo "y=$y"`, "y=1\n"},
		{"readonly", `readonly d=(b=2) w=${d.b}; echo "w=$w"`, "w=2\n"},
		{
			"an export letter refuses after the store",
			`command typeset -x c=(a=1) y=${c.a} 2>/dev/null; echo "st=$? y=$y"`,
			"st=1 y=1\n",
		},
		{
			"an export's trace",
			`set -x; command export c=(a=1) d=2 2>/dev/null`,
			"+ c.a=1\n+ d=2\n+ command export c d\n+ 2> /dev/null\n",
		},
		// An append is stored at its turn though the utility then refuses
		// its word.
		{
			"an append",
			`c=(a=1); command typeset c+=(b=2); typeset -p c`,
			"ksh: typeset: c+: invalid variable name\ntypeset -C c=(a=1;b=2)\n",
		},
		// A walk that stops later keeps the compound, as it keeps the scalars.
		{
			"kept past a failed value",
			`trap 'echo "c=${c.a} x=$x"' EXIT; x=0; typeset c=(a=1) x=1 y=${q?boom}`,
			"ksh: q: boom\nc=1 x=1\n",
		},
		{
			"kept past a refusal",
			`trap 'echo "c=${c.a} d=${d.b} x=$x"' EXIT; typeset -r q=1; x=0; command typeset c=(a=1) x=1 q=2 d=(b=2)`,
			"ksh: q: is read only\nc=1 d= x=1\n",
		},
		// The controls: the order that already agreed, an array literal, and
		// a compound after the scalar it reads.
		{"a scalar first", `typeset y=1 d=(b=$y); echo "d=${d.b}"`, "d=1\n"},
		{"an array literal", `typeset e=(1 2) y=${e[1]}; echo "y=$y"`, "y=2\n"},
		{"one compound reads another", `typeset c=(a=1) d=(b=${c.a}); echo "d=${d.b}"`, "d=1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runKsh(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}

// A frozen compound is refused at its turn: the operands behind it are not
// expanded, so their lines are not written. Measured as above.
func TestAFrozenCompoundOperandIsRefusedAtItsTurn(t *testing.T) {
	t.Parallel()
	src := `typeset -r c=(z=9); set -x; command typeset x=1 c=(a=2) y=3`
	out, st := runKsh(t, t.TempDir(), src)
	want := "+ x=1\nksh: c: is read only\n"
	if out != want || st != 1 {
		t.Errorf("got %q (status %d), want %q (status 1)", out, st, want)
	}
}
