// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A compound head fires once its own words are expanded, inside the
// command's redirections, and `${.sh.command}` names what they came to.
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a
// row, every run identical (#8020). See
// interp.Semantics.DebugTrapHeadFiresOnItsExpansion.
func TestADebugTrapHeadNamesItsExpansion(t *testing.T) {
	const c = `x=2; trap 'print -r -- "C=[${.sh.command}] i=$i"' DEBUG; `
	checkKshDebugRows(t, []kshDebugRow{
		{
			"for names the pass, once assigned",
			c + `for i in a "b c"; do :; done`,
			"C=[for i in a] i=a\nC=[:] i=a\nC=[for i in b c] i=b c\nC=[:] i=b c\n", 0,
		},
		{"for over the parameters", c + `set -- a; for i; do :; done`, "C=[set -- a] i=\nC=[for i in a] i=a\nC=[:] i=a\n", 0},
		{"case names its subject", c + `case "a b" in x) ;; esac`, "C=[case 'a b' in] i=\n", 0},
		{
			"case inside its redirections",
			c + `case a in a) : ;; esac 2>/dev/null`,
			"C=[2> /dev/null] i=\nC=[case a in] i=\nC=[:] i=\n", 0,
		},
		{"(( )) as it expanded", c + `(( $x+1 ))`, "C=[((  2+1  ))] i=\n", 0},
		{"(( )) unspaced", c + `((i=$x*2))`, "C=[(( i=2*2 ))] i=\n", 0},
		{
			"each written part",
			c + `for (( i=$x ; i<$x+1 ; i+=$x )); do :; done`,
			"C=[((  i=2 ))] i=\nC=[((  i<2+1 ))] i=2\nC=[:] i=2\nC=[(( i+=2  ))] i=2\nC=[((  i<2+1 ))] i=4\n", 0,
		},
		{"an unwritten condition is 1", c + `for ((;;)); do break; done`, "C=[(( 1 ))] i=\nC=[break] i=\n", 0},
		{
			"the condition alone",
			c + `for (( ; i<1 ; )); do i=1; done`,
			"C=[((  i<1 ))] i=\nC=[i=1] i=1\nC=[((  i<1 ))] i=1\n", 0,
		},
		{"an exit in the action ends it", `trap 'exit 3' DEBUG; for i in a; do print no; done`, "", 3},
	})
}

// A `[[ … ]]` fires once for each primary it evaluates, naming the primary
// with its operands expanded and a symbol operator quoted. Measured
// 2026-12-28 on ksh93u+ 2012-08-01, `-c` and a script, five runs a row, every
// run identical (#8020). See interp.condFiring.
func TestADebugTrapFiresForEachConditionPrimary(t *testing.T) {
	const c = `x=2; s='*'; trap 'print -r -- "C=[${.sh.command}]"' DEBUG; `
	checkKshDebugRows(t, []kshDebugRow{
		{"each primary", c + `[[ a == a && b = b ]]`, "C=[[[ a '==' a ]]]\nC=[[[ b '==' b ]]]\n", 0},
		{"the one reached", c + `[[ a == b && b = b ]]`, "C=[[[ a '==' b ]]]\n", 1},
		{"a negated primary", c + `[[ ! -n x || -z "" ]]`, "C=[[[ !  -n x ]]]\nC=[[[ -z '' ]]]\n", 0},
		{"a negated group", c + `[[ ! ( a == b ) ]]`, "C=[[[ a '==' b ]]]\n", 0},
		{"a bare word", c + `[[ a ]]`, "C=[[[ -n a ]]]\n", 0},
		{"a lettered operator", c + `[[ 1 -eq 1 ]]`, "C=[[[ 1 -eq 1 ]]]\n", 0},
		{"a symbol operator", c + `[[ a < b ]]`, "C=[[[ a '<' b ]]]\n", 0},
		{"a live pattern", c + `[[ $x == a* ]]`, "C=[[[ 2 '==' a* ]]]\n", 1},
		{"a quoted expansion", c + `[[ a == "$s" ]]`, "C=[[[ a '==' \\* ]]]\n", 1},
		{"a regular expression", c + `[[ ab =~ a ]]`, "C=[[[ ab '==' ~(E)a ]]]\n", 0},
		{"inside its redirections", c + `[[ a == b ]] 2>/dev/null`, "C=[2> /dev/null]\nC=[[[ a '==' b ]]]\n", 1},
		{"an exit in the action ends it", `trap 'exit 4' DEBUG; [[ -n a && -n b ]]; print no`, "", 4},
	})
}
