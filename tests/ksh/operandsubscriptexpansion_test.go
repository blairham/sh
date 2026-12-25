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
