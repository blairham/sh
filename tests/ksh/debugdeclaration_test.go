// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// Each `name=value` operand of a declaration fires the DEBUG trap ahead of
// the declaration's own firing, which names the operand by its name alone.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a
// row, every run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachDeclarationAssignment.
func TestADebugTrapFiresForEachDeclarationAssignment(t *testing.T) {
	const c = `trap 'print -r -- "C=[${.sh.command}] y=$y"' DEBUG; `
	checkKshDebugRows(t, []kshDebugRow{
		{"each operand", c + `typeset y=1 z=2 w`, "C=[y=1] y=1\nC=[z=2] y=1\nC=[typeset y z w] y=1\n", 0},
		{"behind a prefix", c + `x=1 export y=2`, "C=[x=1] y=\nC=[y=2] y=2\nC=[export y] y=2\n", 0},
		// The value is in sight as it was written, and the declaration then
		// stores it with its own attributes.
		{
			"as written, then typed",
			c + `typeset -i y=1+1; print $y`,
			"C=[y=1+1] y=1+1\nC=[typeset -i y] y=1+1\nC=[print 2] y=2\n2\n", 0,
		},
		// And in its own scope: the operand of a local is gone at the return.
		{
			"a local",
			c + `function g { typeset y=1; }; g; print "[$y]"`,
			"C=[g] y=\nC=[y=1] y=1\nC=[typeset y] y=1\nC=[print '[]'] y=\n[]\n", 0,
		},
		// The controls: a word the expansion did not read as an assignment
		// fires nothing of its own, and is written back with its `name=`
		// outside the quotes.
		{"a built operand", c + `n=y; typeset $n=1`, "C=[n=y] y=\nC=[typeset y=1] y=\n", 0},
		{"a quoted operand", c + `typeset "y=a b"`, "C=[typeset y='a b'] y=\n", 0},
		{"a name= field", c + `echo y= "_a=b c" "1a=b c"`, "C=[echo y= _a='b c' '1a=b c'] y=\ny= _a=b c 1a=b c\n", 0},
	})
}
