// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration fires the DEBUG trap once, naming its operands whole.
// Measured 2026-12-28 on bash 5.3.20, `-c` and a script, five runs a row,
// every run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachDeclarationAssignment.
func TestADebugTrapFiresOnceForADeclaration(t *testing.T) {
	const pre = `trap 'echo "T[$BASH_COMMAND] y=$y" >&2' DEBUG; `
	for _, tc := range []struct{ name, src, want string }{
		{"typeset", pre + `typeset y=1 z=2`, "T[typeset y=1 z=2] y=\n"},
		{"export", pre + `export y=1`, "T[export y=1] y=\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st, err := preset.CombinedWithPrelude(t, dialecttest.Base{Dir: t.TempDir()}, tc.src)
			if err != nil {
				t.Fatalf("run %q: %v", tc.src, err)
			}
			if out != tc.want || st != 0 {
				t.Errorf("%s = %q (status %d), want %q", tc.src, out, st, tc.want)
			}
		})
	}
}
