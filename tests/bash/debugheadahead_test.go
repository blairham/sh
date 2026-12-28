// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A `for` head fires ahead of each pass's assignment, naming the loop as
// written. Measured 2026-12-28 on bash 5.3.20, `-c` and a script, five runs,
// every run identical (#8020). See
// interp.Semantics.DebugTrapHeadFiresOnItsExpansion.
func TestADebugTrapHeadFiresAheadOfItsExpansion(t *testing.T) {
	src := `trap 'echo "T[$BASH_COMMAND] i=$i" >&2' DEBUG; for i in a b; do :; done`
	out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	want := "T[for i in a b] i=\nT[:] i=a\nT[for i in a b] i=a\nT[:] i=b\n"
	if out != want || st != 0 {
		t.Errorf("%s = %q (status %d), want %q", src, out, st, want)
	}
}
