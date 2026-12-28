// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A `for` fires one head ahead of the whole loop, before any name is
// assigned. Measured 2026-12-28 on zsh 5.9.3, `-c` and a script, five runs,
// every run identical (#8020). See
// interp.Semantics.DebugTrapHeadFiresOnItsExpansion.
func TestADebugTrapHeadFiresAheadOfItsExpansion(t *testing.T) {
	src := `trap 'echo "i=$i" >&2' DEBUG; for i in a b; do :; done`
	out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	if want := "i=\ni=a\ni=b\n"; out != want || st != 0 {
		t.Errorf("%s = %q (status %d), want %q", src, out, st, want)
	}
}
