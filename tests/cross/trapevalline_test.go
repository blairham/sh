// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// **A signal trap numbered from its own first line still is when it fires
// inside `eval` text** — Runner.evalOffsetHeld. Measured 2026-12-01, bash
// 5.3.20 and dash 0.5.12 on a script file: a two-line body prints `U=2` and a
// one-line body `V=1`, fired inside `eval` text and outside it. bash numbers
// that text on from the `eval`'s line (EvalTextContinuesTheCallersLines), and
// this shell carried the offset into the body: `U=9` and `V=11` (#7131). The
// direct `kill` is the control.
func TestATrapBodyFiredInsideEvalNumbersFromItsOwnFirstLine(t *testing.T) {
	src := "trap ':\necho U=$LINENO' USR1\nx=\":\n:\nkill -USR1 \\$\\$\"\n:\n:\neval \"$x\"\nkill -USR1 $$\n" +
		"trap 'echo V=$LINENO' USR2\neval \"kill -USR2 \\$\\$\"\n"
	for _, name := range []string{"bash", "dash"} {
		out, _, err := presets[name].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
		if err != nil {
			t.Fatal(err)
		}
		if want := "U=2\nU=2\nV=1\n"; out != want {
			t.Errorf("%s: got %q, want %q", name, out, want)
		}
	}
}

// The same body fired in `eval` text inside a function, and in an `eval`
// inside an `eval`: bash 5.3.20 prints `U=2` for both, and this shell printed
// `U=12` and `U=15` (#7131).
func TestATrapBodyFiredInNestedEvalTextNumbersFromItsOwnFirstLine(t *testing.T) {
	src := ": pad\ntrap ':\necho U=$LINENO' USR1\n:\n:\n" +
		"g() { eval \"$(printf ':\\n:\\nkill -USR1 $$')\"; }\ng\n" +
		"eval \"eval \\\"\\$(printf ':\\nkill -USR1 $$')\\\"\"\n"
	out, _, err := presets["bash"].Combined(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatal(err)
	}
	if want := "U=2\nU=2\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
}
