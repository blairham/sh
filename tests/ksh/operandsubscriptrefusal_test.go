// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"
)

// A store refused inside the subscript of a builtin's operand is the
// builtin's refusal, written once: the builtin in front of the sentence and
// in its location, whichever builtin it is. The marker the evaluation stopped
// with used to come out as a second complaint naming the subscript, and the
// one refusal named no builtin. A store in an assignment's subscript is the
// control, and names nothing.
//
// Measured 2026-12-25 on ksh93u+ (`/bin/ksh`), `readonly r=1` first, under
// `-c` and from a script file, where the builtin's rows are located as a
// builtin's (`ksh[1]: read: …`) and the control as the language's (`ksh: line
// 1: …`). This harness writes no location, so the sentences are what it holds
// (#7628).
func TestAStoreRefusedInAnOperandsSubscriptIsTheBuiltinsRefusal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src, said string
		status    int
	}{
		{`read "x[r=5]" <<< v; echo "same $?"`, "read: r: is read only\nsame 1\n", 0},
		{`read -A "x[r=5]" <<< v; echo "same $?"`, "read: r: is read only\nsame 1\n", 0},
		{`read "x[y[r=5]]" <<< v; echo "same $?"`, "read: r: is read only\nsame 1\n", 0},
		{`typeset "x[r=5]=v"; echo same`, "typeset: r: is read only\n", 1},
		{`export "x[r=5]=v"; echo same`, "export: r: is read only\n", 1},
		{`readonly "x[r=5]=v"; echo same`, "readonly: r: is read only\n", 1},
		{`x[r=5]=v; echo same`, "r: is read only\n", 1},
	} {
		out, st := runKsh(t, t.TempDir(), "readonly r=1; "+c.src)
		if want := "ksh: " + c.said; out != want || st != c.status {
			t.Errorf("%s\n got %q (status %d)\nwant %q (status %d)", c.src, out, st, want, c.status)
		}
	}
}
