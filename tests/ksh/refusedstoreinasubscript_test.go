// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// A store refused inside an element's brackets in arithmetic is written once.
// The marker the evaluation stopped with used to be worded as the subscript's
// own failure, as a second complaint naming the subscript. Measured 2026-12-25
// on ksh93u+ under `-c`: `readonly r=1; (( x[r=5] )); echo same` is `r: is
// read only` alone and ends at 1, and `let "x[r=5]"` is `let: r: is read
// only` with `same 1` behind it (#7193).
func TestAStoreRefusedInAnArithmeticSubscriptIsWrittenOnce(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src, tail string
		status    int
	}{
		{`readonly r=1; (( x[r=5] )); echo same`, "r: is read only\n", 1},
		{`readonly r=1; (( x[r=5] = 2 )); echo same`, "r: is read only\n", 1},
		{`readonly r=1; let "x[r=5]"; echo "same $?"`, "let: r: is read only\nsame 1\n", 0},
	} {
		out, st := runKsh(t, t.TempDir(), c.src)
		if strings.Count(out, "read only") != 1 || strings.Contains(out, "already reported") ||
			!strings.HasSuffix(out, c.tail) || st != c.status {
			t.Errorf("%s\n got %q (status %d)\nwant one refusal ending %q (status %d)", c.src, out, st, c.tail, c.status)
		}
	}
}
