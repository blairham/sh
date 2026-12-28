// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// Each row in this file is a transcript measured 2026-12-28 on GNU bash
// 5.3.20, `-c` with `X` as `$0`, five runs a row with every run identical,
// and the same read as a script file (#8036).

// An `export` or `readonly` operand over a chain to a self reference with no
// cell of the shell's behind it lands on the shell's own cell of the
// operand's name. **The operand's own name is where it lands**, past every
// call that shadowed it: the letter goes on and the value goes, or the value
// goes in where the line puts no letter on. Before this nothing outside the
// call took either, and `declare -p w` said `w: not found`.
func TestAnExportOverAChainToASelfReferenceWithNoCellLandsOnTheShellsOwnName(t *testing.T) {
	t.Parallel()
	const (
		in    = "f() { declare -gn q=q; local -n w=q; "
		out   = "; }; f; declare -p w"
		qpair = "X: line 1: declare: warning: q: circular name reference\n" +
			"X: line 1: warning: q: circular name reference\n"
		cw = "X: line 1: warning: w: circular name reference\n"
		dw = "X: line 1: warning: w: maximum nameref depth (8) exceeded\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{"export with no value", in + "export w" + out, qpair + cw + dw + "declare -x w\n"},
		{"export over a value the shell has", "w=G; " + in + "export w=1" + out, qpair + dw + cw + dw + "declare -x w\n"},
		{"export keeps the shell's letters", "declare -i w=3; " + in + "export w" + out, qpair + cw + dw + "declare -ix w\n"},
		{"readonly", in + "readonly w=1" + out, qpair + dw + cw + dw + "declare -r w\n"},
		{
			"readonly over an exported cell", "export w=G; " + in + "readonly w=1" + out,
			qpair + dw + cw + dw + "declare -rx w\n",
		},
		{"export -n with a value", in + "export -n w=1" + out, qpair + dw + cw + "declare -- w=\"1\"\n"},
		{"export -n keeps the letter", "export w=G; " + in + "export -n w=1" + out, qpair + dw + cw + "declare -x w=\"1\"\n"},
		{"export -n with no value moves nothing", "w=G; " + in + "export -n w" + out, qpair + cw + "declare -- w=\"G\"\n"},
		{
			"past a caller's local",
			in + "export w; }; h() { local w=H; f; declare -p w; }; h; declare -p w",
			qpair + cw + dw + "declare -- w=\"H\"\ndeclare -x w\n",
		},
		{
			"over the call's own chain",
			"f() { local -n x=x; local -n z=x; export z; }; f; declare -p z",
			"X: line 1: local: warning: x: circular name reference\nX: line 1: warning: x: circular name reference\n" +
				"X: line 1: warning: z: circular name reference\n" +
				"X: line 1: warning: z: maximum nameref depth (8) exceeded\ndeclare -x z\n",
		},
	})
}

// A declaration through a reference whose chain reaches a self reference with
// a cell of the shell's behind it declares the self reference. **Where the
// shell has a cell, the self reference is what the declaration declares**:
// the call's own takes the letters, the aim and the append, and a caller's
// is declared afresh in the call that declares. Both warnings come first, the
// operand's and then the self reference's. Before this the call's own rows
// put the letter on z, said nothing without a value and aimed `z+=y` at y;
// the caller's rows said the depth warning and made nothing.
func TestADeclarationOverAChainToASelfReferenceWithACellDeclaresTheSelfReference(t *testing.T) {
	t.Parallel()
	const (
		in   = "x=5; f() { local -n x=x; local -n z=x; "
		out  = `; echo "st=$?"; declare -p x z; }; f`
		pair = "X: line 1: local: warning: x: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n" +
			"X: line 1: warning: z: circular name reference\n" +
			"X: line 1: warning: x: circular name reference\n"
		z    = "declare -n z=\"x\"\n"
		qin  = "q=4; g() { local -n w=q; "
		qout = "; declare -p q; }; f() { local -n q=q; g; }; f; declare -p q"
		qp   = "X: line 1: local: warning: q: circular name reference\n" +
			"X: line 1: warning: q: circular name reference\n" +
			"X: line 1: warning: w: circular name reference\n" +
			"X: line 1: warning: q: circular name reference\n"
		q4 = "declare -- q=\"4\"\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{"the letter goes with the aim", in + "declare -x z=y" + out, pair + "st=0\ndeclare -nx x=\"y\"\n" + z},
		{"local", in + "local -x z=y" + out, pair + "st=0\ndeclare -nx x=\"y\"\n" + z},
		{"a letter with no value", in + "declare -x z" + out, pair + "st=0\ndeclare -nx x=\"x\"\n" + z},
		{"no value, no letter", in + "declare z" + out, pair + "st=0\ndeclare -n x=\"x\"\n" + z},
		{"readonly", in + "declare -r z" + out, pair + "st=0\ndeclare -nr x=\"x\"\n" + z},
		{"the integer letter", in + "declare -i z=y" + out, pair + "st=1\ndeclare -in x=\"x\"\n" + z},
		{"an append", in + "declare z+=y" + out, pair + "st=0\ndeclare -n x=\"xy\"\n" + z},
		{"local's append", in + "local z+=y" + out, pair + "st=0\ndeclare -n x=\"xy\"\n" + z},
		{
			"a refused value takes the letter with it", in + "declare -i z=1" + out,
			pair + "X: line 1: declare: `1': invalid variable name for name reference\nst=1\ndeclare -n x=\"x\"\n" + z,
		},
		{
			"through a caller's reference",
			"x=5; g() { local -n x=x; declare -x z; declare -p x; }; f() { local -n z=x; g; }; f",
			pair + "declare -nx x=\"x\"\n",
		},
		{"a caller's self reference: a fresh local", qin + "declare w=y" + qout, qp + "declare -- q=\"y\"\n" + q4},
		{"a caller's self reference: the letter", qin + "declare -x w=y" + qout, qp + "declare -x q=\"y\"\n" + q4},
		{"a caller's self reference: no value", qin + "declare w" + qout, qp + "declare -- q\n" + q4},
		{"a caller's self reference: local", qin + "local w=y" + qout, qp + "declare -- q=\"y\"\n" + q4},
		{"a caller's self reference: the integer letter", qin + "declare -i w=2+3" + qout, qp + "declare -i q=\"5\"\n" + q4},
	})
}

// `local` over a reference that resolves outward is the declaration's route,
// as `declare` is. **The value decides whether the line's letters stay**: a
// value that is no name is refused before them, and a line with no value
// says the circular pair and keeps them. Before this `local` kept a refused
// line's letter and said nothing with no value, and `local x+=foo` over a
// self reference wrote `xfoo` into the shell's own x.
func TestLocalOverAnOutwardReferenceIsTheDeclarationsRoute(t *testing.T) {
	t.Parallel()
	const (
		in   = "x=G; g() { declare -n x=y y=x; "
		out  = `; echo "st=$?"; declare -p x; }; g; declare -p x`
		pair = "X: line 1: warning: x: circular name reference\nX: line 1: warning: x: circular name reference\n"
		g    = "declare -- x=\"G\"\n"
	)
	runSelfRefChainRows(t, []selfRefChainRow{
		{
			"a refused value takes the letter with it", in + "local -x x=1" + out,
			pair + "X: line 1: local: `1': invalid variable name for name reference\nst=1\ndeclare -n x=\"y\"\n" + g,
		},
		{"a letter with no value", in + "local -x x" + out, pair + "st=0\ndeclare -nx x=\"y\"\n" + g},
		{"no value, no letter", in + "local x" + out, pair + "st=0\ndeclare -n x=\"y\"\n" + g},
		{"control: a name aims it", in + "local -x x=foo" + out, pair + "st=0\ndeclare -nx x=\"foo\"\n" + g},
		{
			"an append over a self reference",
			"x=G; g() { local -n x=x; local x+=foo; declare -p x; }; g; declare -p x",
			"X: line 1: local: warning: x: circular name reference\n" + pair +
				"X: line 1: warning: x: circular name reference\ndeclare -n x=\"xfoo\"\n" + g,
		},
		{
			"over a chain to a self reference with no cell",
			"f() { declare -gn q=q; local -n w=q; local -x w; declare -p w; }; f",
			"X: line 1: declare: warning: q: circular name reference\nX: line 1: warning: q: circular name reference\n" +
				"X: line 1: warning: w: circular name reference\nX: line 1: warning: w: circular name reference\n" +
				"declare -nx w=\"q\"\n",
		},
	})
}
