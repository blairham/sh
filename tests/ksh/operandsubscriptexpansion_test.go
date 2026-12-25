// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A store refused in a `$(( ))` inside `let`'s subscript is written once and
// is the builtin's failure: `let` goes on at 1. The marker the evaluation
// stopped with used to come out as a second complaint, `r=5: readonly refusal
// already reported`. Measured 2026-12-25 on ksh93u+ under `-c` (#7633).
func TestAStoreRefusedInLetsSubscriptExpansionIsWrittenOnce(t *testing.T) {
	t.Parallel()
	const src = `readonly r=1; let 'x[$((r=5))]'; echo "same $?"`
	const want = "ksh: let: r: is read only\nsame 1\n"
	if out, st := runKsh(t, t.TempDir(), src); out != want || st != 0 {
		t.Errorf("%s\n got %q (status %d)\nwant %q (status 0)", src, out, st, want)
	}
}

// A `$(( ))` that fails inside `let`'s own arithmetic — a subscript's
// brackets, or a value read again as an expression — is `let`'s failure: the
// builtin is named in front of the sentence, and the evaluation stops there,
// so nothing behind it in the expression or in the operands after it runs.
// The control holds the `$((1+))` fixed and moves it into `let`'s word, where
// it is expanded before the builtin starts and is the bare expansion failure.
// A store refused in a value read again is written once.
//
// Measured 2026-12-25 on ksh93u+ (`/bin/ksh`) under `-c`, a script file and
// standard input, which name `let` in the same place (#7640).
func TestAFailedExpansionInLetsArithmeticIsLetsFailure(t *testing.T) {
	t.Parallel()
	const tokens = "ksh: let: 1+: more tokens expected\n"
	for _, c := range []struct {
		src, want string
		status    int
	}{
		{`let 'x[$((1+))]'; echo "same $?"`, tokens + "same 1\n", 0},
		{`let 'x[$((1 2))]'; echo "same $?"`, "ksh: let: 1 2: arithmetic syntax error\nsame 1\n", 0},
		{`let 'x[$((1+))]' 'w=2'; echo "st=$? w=$w"`, tokens + "st=1 w=\n", 0},
		{`x=(5 6 7); let "z=x[\$((1+))]" "w=2"; echo "st=$? z=$z w=$w"`, tokens + "st=1 z= w=\n", 0},
		{`typeset -A m; let 'm[$((1+))]' 'w=2'; echo "st=$? w=$w"`, tokens + "st=1 w=\n", 0},
		{`v='x[$((1+))]'; let 'y=v' 'w=2'; echo "st=$? w=$w"`, tokens + "st=1 w=\n", 0},
		{`readonly r=1; v='x[r=5]'; let 'y=v' 'w=2'; echo "st=$? w=$w"`, "ksh: let: r: is read only\nst=1 w=\n", 0},
		// The control: expanded before `let` runs, so not `let`'s.
		{`let "$((1+))"; echo same`, "ksh: 1+: more tokens expected\n", 1},
	} {
		if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != c.status {
			t.Errorf("%s\n got %q (status %d)\nwant %q (status %d)", c.src, out, st, c.want, c.status)
		}
	}
}
