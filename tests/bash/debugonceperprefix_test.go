// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A command fires the DEBUG trap once whatever its assignment prefix, and a
// command of assignments alone fires once. Measured 2026-12-28 on bash
// 5.3.20, `-c` and a script, five runs a row, every run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachPrefixAssignment.
func TestADebugTrapFiresOnceWhateverThePrefix(t *testing.T) {
	const pre = `trap 'echo "T[$BASH_COMMAND] x=$x" >&2' DEBUG; `
	for _, tc := range []struct{ name, src, want string }{
		{"a regular builtin", pre + `x=1 y=2 true 2>/dev/null`, "T[x=1 y=2 true 2> /dev/null] x=\n"},
		{"a special builtin", pre + `x=1 :`, "T[x=1 :] x=\n"},
		{"assignments alone", pre + `x=1 y=2`, "T[x=1 y=2] x=\n"},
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
