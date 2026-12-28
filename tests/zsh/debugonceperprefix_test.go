// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A command fires the DEBUG trap once whatever its assignment prefix.
// Measured 2026-12-28 on zsh 5.9.3, `-c` and a script, five runs a row, every
// run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachPrefixAssignment.
func TestADebugTrapFiresOnceWhateverThePrefix(t *testing.T) {
	const pre = `trap 'echo "T[$ZSH_DEBUG_CMD] x=$x" >&2' DEBUG; `
	for _, tc := range []struct{ name, src, want string }{
		{"a regular builtin", pre + `x=1 y=2 true 2>/dev/null`, "T[x=1 y=2 true 2> /dev/null] x=\n"},
		{"a special builtin", pre + `x=1 :`, "T[x=1 :] x=\n"},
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
