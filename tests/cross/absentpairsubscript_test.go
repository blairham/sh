// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **A subscript written as a pair on a name holding nothing still runs its
// arithmetic.** Measured 2026-12-01 under `-c`, `x` never created, bash
// 5.3.20, ksh93u+ and zsh 5.9.2: every row below is what all three print,
// where this shell left `i` and `j` at 0 (#7194). In bash and ksh93 the comma
// is the arithmetic operator; in zsh the two ends of the range each run, the
// one beside a flag group too. The array that exists is the control.
func TestAPairSubscriptOnAnAbsentNameRunsItsArithmetic(t *testing.T) {
	rows := []struct{ src, want string }{
		{`i=0; : ${x[i++,1]}; echo $i`, "1\n"},
		{`i=0; j=0; : ${x[i++,j+=5]}; echo "$i $j"`, "1 5\n"},
		{`i=0; echo "[${x[i++,1]}]"; echo $i`, "[]\n1\n"},
		{`x=(a b); i=0; : ${x[i++,1]}; echo $i`, "1\n"},
	}
	for _, name := range []string{"bash", "ksh", "zsh"} {
		for _, c := range rows {
			out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != c.want {
				t.Errorf("%s: %s: got %q, want %q", name, c.src, out, c.want)
			}
		}
	}
	// zsh's flagged end searches nothing and the other end still runs.
	out, _, err := presets["zsh"].Combined(t, dialecttest.Base{Dir: t.TempDir()}, `i=0; : ${x[(r)a,i++]}; echo $i`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if out != "1\n" {
		t.Errorf("zsh: flagged end: got %q, want %q", out, "1\n")
	}
}
