// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A declaration that adds a value letter over a compound variable folds the
// compound into its text read through the letter, at the utility, after every
// operand is stored. Measured 2026-12-28 on ksh93u+ 2012-08-01 (`/bin/ksh`)
// from script files and `-c`, five runs each, where this shell kept the
// compound (#8093). See interp/compoundundervalueletter.go.
func TestAValueLetterFoldsACompound(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, src, want string }{
		// The issue's rows.
		{"the integer letter", `typeset -i c=(a=1+1); typeset -p c`, "typeset -i c=2\n"},
		{"a later operand reads the member", `typeset -i c=(a=1+1) y=${c.a}; echo "y=$y"`, "y=2\n"},
		// The text is evaluated: the member's assignment runs as arithmetic,
		// and the members go with the compound.
		{"the text's assignment runs", `typeset -i c=(a=1+1); echo "a=$a m=${!c.*}"`, "a=2 m=\n"},
		{"a member that is not a number", `typeset -i c=(a=x); typeset -p c`, "typeset -i c=0\n"},
		{"a base", `typeset -i8 c=(a=9); typeset -p c`, "typeset -i 8 c=8#11\n"},
		{"a later operand reads the text", `typeset -i c=(a=1) x=$c; echo "x=$x"`, "x=1\n"},
		{"the old compound", `c=(a=1); typeset -i c=(b=2) y=$c; echo "y=$y"; typeset -p c`, "y=2\ntypeset -i c=2\n"},
		{"two compounds", `typeset -i c=(a=2) d=(b=3); typeset -p c d`, "typeset -i c=2\ntypeset -i d=3\n"},
		{"the readonly letter beside it", `typeset -ri c=(a=1+1); typeset -p c`, "typeset -r -i c=2\n"},
		// The other value letters.
		{"the float letter", `typeset -F c=(a=1); typeset -p c`, "typeset -F c=1.0000000000\n"},
		{"the exponent letter", `typeset -E c=(a=1); typeset -p c`, "typeset -E c=1\n"},
		{"the upper letter", `typeset -u c=(a=xy) y=${c.a}; typeset -p c y`, "typeset -u c=$'(\\n\\tA=XY\\n)'\ntypeset -u y=XY\n"},
		{"the lower letter", `typeset -l c=(a=XY); echo "$c|${c.a}"`, "(\n\ta=xy\n)|\n"},
		// A name already holding a compound, with no value on the line.
		{"a standing compound", `c=(a=1); typeset -i c; typeset -p c`, "typeset -i c=1\n"},
		{"a standing compound, upper", `c=(a=1 b=2); typeset -u c; typeset -p c`, "typeset -u c=$'(\\n\\tA=1\\n\\tB=2\\n)'\n"},
		// In a function, where the compound is the local the line makes.
		{
			"a function's local",
			`function f { typeset -i c=(a=1+1); typeset -p c; }; c=(z=9); f; echo "${c.z}"`,
			"typeset -i c=2\n9\n",
		},
		{"a POSIX-form function", `f() { typeset -i c=(a=1+1); typeset -p c; }; f`, "typeset -i c=2\n"},
		// Text that is not one expression: refused, and the compound is gone.
		{
			"two members are not one expression",
			`command typeset -i c=(a=1 b=2); echo "st=$?"; typeset -p c`,
			"ksh: typeset: (\n\ta=1\n\tb=2\n): arithmetic syntax error\nst=1\ntypeset -i c\n",
		},
		// The trace is the member's line and the command's, as without the
		// letter.
		{"the trace", `set -x; typeset -i c=(a=1+1) x=1`, "+ c.a=1+1\n+ x=1\n+ typeset -i c x\n"},
		// The controls: the letter on an earlier line does not fold a later
		// assignment, and the array letters keep their arrays.
		{"an assignment under the letter", `typeset -i c; c=(a=1+1); typeset -p c`, "typeset -i c=(a=1+1)\n"},
		{"an indexed array", `typeset -ia c=(1 2); typeset -p c`, "typeset -a -i c=(1 2)\n"},
		{"a table", `typeset -iA m=([k]=1+1); typeset -p m`, "typeset -A -i m=([k]=2)\n"},
		// And a later operand's own letter reads the name the fold left:
		// `c.a` is gone by the time `y` is evaluated, so it is 0.
		{"the fold is behind the later operand", `typeset -i c=(a=1+1) y=${!c.*}; typeset -p y`, "typeset -i y=0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if out, _ := runKsh(t, t.TempDir(), c.src); out != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}
