// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A `$(( ))` that fails while a builtin operand's subscript is expanded is a
// failed expansion: written once, and it gives up the line on every route,
// `-c` included. It is not a bad subscript, which gives a `-c` string up
// whole, and the pair that says so holds the builtin and the sentence fixed:
// `read 'x[$(echo 1+)]'` expands to a subscript of `1+` and ends the `-c`
// string, where `read 'x[$((1+))]'` gives up only the line. A store refused in
// the `$(( ))` is the same failed expansion, written once.
//
// Measured 2026-12-25 against bash 5.3.20 (`/opt/homebrew/bin/bash`),
// `readonly r=1` first, `; echo "same $?"` behind the case and `echo "line2
// st=$?"` on the next line, byte for byte and status for status on `-c`, a
// script file and standard input. This shell wrote the sentence two or three
// times — the round's, then the subscript's own reading of what the round
// left, and for a refused store the marker the evaluation stopped with — and
// `read`, `printf -v` and `let` carried on (#7633).
func TestAFailedExpansionInAnOperandsSubscriptGivesUpTheLine(t *testing.T) {
	t.Parallel()
	const syntaxErr = `1+: arithmetic syntax error: operand expected (error token is "+")` + "\n"
	const refusal = "r: readonly variable\n"
	src := func(c string) string {
		return "readonly r=1; " + c + "; echo \"same $?\"\necho \"line2 st=$?\""
	}
	for _, c := range []struct{ src, sentence string }{
		{`read 'x[$((1+))]' <<< v`, syntaxErr},
		{`read 'y' 'x[$((1+))]' <<< v`, syntaxErr},
		{`printf -v 'x[$((1+))]' v`, syntaxErr},
		{`declare 'x[$((1+))]=v'`, syntaxErr},
		{`declare -a 'x[$((1+))]=v'`, syntaxErr},
		{`test -v 'x[$((1+))]'`, syntaxErr},
		{`let 'x[$((1+))]'`, syntaxErr},
		{`read 'x[$((1/0))]' <<< v`, `1/0: division by 0 (error token is "0")` + "\n"},
		{`f() { read 'x[$((1+))]' <<< v; echo "in $?"; }; f`, syntaxErr},
		{`read 'x[$((1+))]' <<< v || echo caught`, syntaxErr},
		{`read 'x[$((r=5))]' <<< v`, refusal},
		{`printf -v 'x[$((r=5))]' v`, refusal},
		{`declare 'x[$((r=5))]=v'`, refusal},
		{`let 'x[$((r=5))]'`, refusal},
	} {
		out, st := runBashCommandString(t, src(c.src))
		if want := "bash: line 1: " + c.sentence + "line2 st=1\n"; out != want || st != 0 {
			t.Errorf("-c %s\n got %q (status %d)\nwant %q (status 0)", c.src, out, st, want)
		}
		file := runBashFileCombined(t, src(c.src))
		if want := "f.sh: line 1: " + c.sentence + "line2 st=1\n"; file != want {
			t.Errorf("file %s\n got %q\nwant %q", c.src, file, want)
		}
	}
	// Inside `eval` the string it was handed is what is given up, and `eval`
	// leaves 1 behind.
	const ev = `eval "read 'x[\$((1+))]' <<< v; echo in"`
	if out, st := runBashCommandString(t, src(ev)); out != "bash: line 1: "+syntaxErr+"same 1\nline2 st=0\n" || st != 0 {
		t.Errorf("-c %s\n got %q (status %d)", ev, out, st)
	}
	// The control: a subscript that expands to `1+` is a bad subscript, which
	// gives the whole `-c` string up, with the same sentence.
	const bad = `read 'x[$(echo 1+)]' <<< v`
	if out, st := runBashCommandString(t, src(bad)); out != "bash: line 1: "+syntaxErr || st != 1 {
		t.Errorf("-c %s\n got %q (status %d)", bad, out, st)
	}
	if file := runBashFileCombined(t, src(bad)); !strings.HasSuffix(file, "line2 st=1\n") {
		t.Errorf("file %s\n got %q", bad, file)
	}
}

// A store refused while a value is read again as `let`'s expression is
// written once: the marker the evaluation stopped with came out as a second
// complaint naming the value, `x[r=5]: readonly refusal already reported`.
// Measured 2026-12-25 on bash 5.3.20 under `-c` and a script file (#7640).
func TestAStoreRefusedInAValueLetReadsAgainIsWrittenOnce(t *testing.T) {
	t.Parallel()
	const src = "readonly r=1; v='x[r=5]'; let 'y=v' 'w=2'; echo \"st=$? $w\"\necho \"line2 st=$?\""
	if out, _ := runBashCommandString(t, src); out != "bash: line 1: r: readonly variable\n" {
		t.Errorf("-c\n got %q", out)
	}
	if file := runBashFileCombined(t, src); file != "f.sh: line 1: r: readonly variable\nline2 st=1\n" {
		t.Errorf("file\n got %q", file)
	}
}
