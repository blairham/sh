// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A command fires the DEBUG trap once whatever its redirections. Measured
// 2026-12-28 on zsh 5.9.3, `-c` and a script, five runs a row, every run
// identical (#8019). See interp.Semantics.DebugTrapFiresForEachRedirection.
func TestADebugTrapFiresOnceWhateverTheRedirections(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{
			"two redirections",
			`trap 'echo "T[$ZSH_DEBUG_CMD]" >&2' DEBUG; echo a 2>/dev/null 3>/dev/null`,
			"T[echo a 2> /dev/null 3> /dev/null]\na\n",
		},
		// One for `:` and one for the `echo`, which fires ahead of its word.
		{"counted", `n=0; trap 'n=$((n+1))' DEBUG; : 2>/dev/null 3>/dev/null; echo $n`, "2\n"},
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
