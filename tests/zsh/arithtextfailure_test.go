// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestAFailedExpansionInAnArithmeticCommandIsTheConstructs: the construct
// catches it, leaves its own 2 and the line carries on — and what was left of
// the text is not evaluated, so nothing is stored. Measured 2026-10-31 on zsh
// 5.9.2 under `-c`. The expansion `$(( ))` stops the same way and ends the
// shell, as any failed expansion in a command's words does here. See
// interp.Semantics.FailedExpansionEscapesAnArithmeticCommand (#7189).
func TestAFailedExpansionInAnArithmeticCommandIsTheConstructs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src, want string
		status    int
	}{
		{"(( $((1/0)) + 1 )); echo \"same=$?\"\necho \"next=$?\"", "zsh:1: division by zero\nsame=2\nnext=0\n", 0},
		{"(( b = $((1/0)) + 1 )); echo \"same=$? b=$b\"", "zsh:1: division by zero\nsame=2 b=\n", 0},
		{"echo $(( b = 15 $((1/0)) )); echo \"b=$b\"", "zsh:1: division by zero\n", 1},
		// A refused store in the text is caught the same way, though as a
		// command's word it ends the shell, and the refused expansion is
		// traced empty. Measured 2026-12-25 on zsh 5.9.3 under `-c` (#7192).
		{"readonly a; (( b = 15 + ${a[1]:=x}0 )); echo \"same=$? b=$b\"\necho \"next=$?\"", "zsh:1: read-only variable: a\nsame=2 b=\nnext=0\n", 0},
		{"readonly a; (( a[${a[1]:=x}]=5 )); echo \"same=$?\"", "zsh:1: read-only variable: a\nsame=2\n", 0},
		{"readonly a; (( b = $(( ${a[1]:=x} )) )); echo \"same=$?\"", "zsh:1: read-only variable: a\nsame=2\n", 0},
		{"readonly a; f() { (( b = ${a[1]:=x} )); echo \"in=$?\"; }; f; echo \"next=$?\"", "f: read-only variable: a\nin=2\nnext=0\n", 0},
		{"set -x; readonly a; (( b = 15 + ${a[1]:=x}0 + $((2+3)) ))", "+zsh:1> readonly a\n+zsh:1> ((zsh:1: read-only variable: a\n  b = 15 +  ))\n", 2},
		{"readonly a; echo ${a[1]:=x}; echo next", "zsh:1: read-only variable: a\n", 1},
		{"readonly a; echo $(( ${a[1]:=x} )); echo next", "zsh:1: read-only variable: a\n", 1},
		{"(( b = ${x:?boom} )); echo next", "zsh:1: x: boom\n", 1},
		// A store refused inside a nested `$(( ))` is the same failed
		// expansion and is caught the same way, where the same `$((r=5))`
		// in a command's word ends the shell. Measured 2026-12-25 on zsh
		// 5.9.3 under `-c` and a script file (#7642).
		{"readonly r=1; (( b = $((r=5)) )); echo \"same=$?\"\necho \"next=$?\"", "zsh:1: read-only variable: r\nsame=2\nnext=0\n", 0},
		{"readonly r=1; (( x[$((r=5))] )); echo \"same=$?\"", "zsh:1: read-only variable: r\nsame=2\n", 0},
		{"readonly r=1; (( b = $(( $((r=5)) + 1 )) )); echo \"same=$?\"", "zsh:1: read-only variable: r\nsame=2\n", 0},
		{"readonly r=1; (( b = ${c:=1} + $((r=5)) )); echo \"same=$?\"", "zsh:1: read-only variable: r\nsame=2\n", 0},
		{"readonly r=1; f() { (( b = $((r=5)) )); echo \"in=$?\"; }; f; echo \"next=$?\"", "f: read-only variable: r\nin=2\nnext=0\n", 0},
		{"readonly r=1; echo $((r=5)); echo next", "zsh:1: read-only variable: r\n", 1},
		// And the subscript on a name holding nothing runs once, as it
		// already did here: this column never asked the reach.
		{`i=0; : ${x[i++]}; echo $i`, "1\n", 0},
	} {
		out, st := runZsh(t, t.TempDir(), c.src)
		if out != c.want || st != c.status {
			t.Errorf("%s\n got %q (status %d)\nwant %q (status %d)", c.src, out, st, c.want, c.status)
		}
	}
}
