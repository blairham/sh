// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration fires the DEBUG trap once, and the action does not see its
// values. Measured 2026-12-28 on zsh 5.9.3, `-c` and a script, five runs a
// row, every run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachDeclarationAssignment.
func TestADebugTrapFiresOnceForADeclaration(t *testing.T) {
	src := `n=0; trap 'n=$((n+1)); echo "y=$y" >&2' DEBUG; typeset y=1 z=2; trap - DEBUG; echo $n`
	out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, src)
	if err != nil {
		t.Fatalf("run %q: %v", src, err)
	}
	if want := "y=\ny=1\n2\n"; out != want || st != 0 {
		t.Errorf("%s = %q (status %d), want %q", src, out, st, want)
	}
}
