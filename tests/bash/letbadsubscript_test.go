// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A subscript that will not evaluate inside `let`'s expression is the
// subscript's failure, as it is inside `(( ))`: the sentence carries no `let:`
// in front of it and gives up the line, or the whole of a `-c` string. A store
// refused inside the brackets is the same give-up with the refusal as its only
// sentence. `let`'s own arithmetic is the control, which keeps its prefix and
// carries on at 1.
//
// Measured 2026-12-25 against bash 5.3.20 (`/opt/homebrew/bin/bash`),
// `readonly r=1` first, `; echo "same $?"` behind the case and `echo "line2
// st=$?"` on the next line, byte for byte and status for status on `-c`, a
// script file and standard input (#7627).
func TestABadSubscriptInsideLetGivesUpLikeAnArithmeticCommand(t *testing.T) {
	t.Parallel()
	const syntaxErr = `1+: arithmetic syntax error: operand expected (error token is "+")` + "\n"
	const refusal = "r: readonly variable\n"
	for _, c := range []struct{ src, sentence string }{
		{`let "x[1+]"`, syntaxErr},
		{`let "y = 1 + x[1+]"`, syntaxErr},
		{`let "a=1" "x[1+]"`, syntaxErr},
		{`let "x[y[1+]]"`, syntaxErr},
		{`let "x[1+]=3"`, syntaxErr},
		{`f() { let "x[1+]"; echo in; }; f`, syntaxErr},
		{`let "x[r=5]"`, refusal},
	} {
		src := "readonly r=1; " + c.src + "; echo \"same $?\"\necho \"line2 st=$?\""
		out, st := runBashCommandString(t, src)
		if want := "bash: line 1: " + c.sentence; out != want || st != 1 {
			t.Errorf("-c %s\n got %q (status %d)\nwant %q (status 1)", c.src, out, st, want)
		}
		file := runBashFileCombined(t, src)
		if want := "f.sh: line 1: " + c.sentence + "line2 st=1\n"; file != want {
			t.Errorf("file %s\n got %q\nwant %q", c.src, file, want)
		}
	}
	// The control: the builtin's own arithmetic failing is the builtin's.
	src := "let \"1+\"; echo \"same $?\"\necho \"line2 st=$?\""
	out, st := runBashCommandString(t, src)
	if want := "bash: line 1: let: " + syntaxErr + "same 1\nline2 st=0\n"; out != want || st != 0 {
		t.Errorf("-c control\n got %q (status %d)\nwant %q (status 0)", out, st, want)
	}
	if strings.Contains(runBashFileCombined(t, "let \"x[1+]\"\n"), "let:") {
		t.Errorf("a bad subscript inside let is named as let's own failure")
	}
}
