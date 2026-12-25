// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A store refused inside a subscript's own expression is the subscript's
// failure: a `-c` string is given up whole, as it is for `${x[1+]}`, where a
// script file gives up only the line. The same store outside brackets — in a
// bare `$(( ))`, in a `$(( ))` nested inside the brackets, which is expanded
// before the subscript is read, or in a substring's offset — gives up the line
// on both routes. And a refusal inside an element's brackets in arithmetic is
// written once, where the marker the evaluation stopped with used to come out
// as a second complaint.
//
// Measured 2026-12-25 against bash 5.3.20 (`/opt/homebrew/bin/bash`), `readonly
// r=1` first, `; echo same` behind the case and `echo "line2 st=$?"` on the
// next line, byte for byte and status for status (#7193).
func TestAStoreRefusedInASubscriptGivesUpWhatABadSubscriptDoes(t *testing.T) {
	t.Parallel()
	const refusal = "bash: line 1: r: readonly variable\n"
	whole := []string{
		`echo ${x[r=5]}`,
		`y=(1); echo ${y[r=5]}`,
		`echo "${x[r=5]:-d}"`,
		`x[r=5]=1`,
		`x=([r=5]=1)`,
		`read "x[r=5]" <<< v`,
		`[[ -v x[r=5] ]]`,
		`echo ${x[y[r=5]]}`,
		`echo $(( x[r=5] ))`,
		`(( x[r=5] ))`,
		`eval "echo \${x[r=5]}; echo in"`,
		`f() { echo ${x[r=5]}; echo in; }; f`,
	}
	line := []string{
		`echo $(( r=5 ))`,
		`echo ${x[$((r=5))]}`,
		`x=(1); echo ${x[@]:r=5}`,
	}
	src := func(c string) string {
		return "readonly r=1; " + c + "; echo same\necho \"line2 st=$?\""
	}
	for _, c := range whole {
		out, st := runBashCommandString(t, src(c))
		if out != refusal || st != 1 {
			t.Errorf("-c %s\n got %q (status %d)\nwant %q (status 1)", c, out, st, refusal)
		}
		file := runBashFileCombined(t, src(c))
		if want := strings.Replace(refusal, "bash", "f.sh", 1) + "line2 st=1\n"; file != want {
			t.Errorf("file %s\n got %q\nwant %q", c, file, want)
		}
	}
	for _, c := range line {
		out, st := runBashCommandString(t, src(c))
		if want := refusal + "line2 st=1\n"; out != want || st != 0 {
			t.Errorf("-c %s\n got %q (status %d)\nwant %q (status 0)", c, out, st, want)
		}
	}
}
