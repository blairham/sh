// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A command fires the DEBUG trap once whatever its redirections, and a
// compound command's redirections fire nothing. Measured 2026-12-28 on bash
// 5.3.20, `-c` and a script, five runs a row, every run identical (#8019). See
// interp.Semantics.DebugTrapFiresForEachRedirection.
func TestADebugTrapFiresOnceWhateverTheRedirections(t *testing.T) {
	const pre = `trap 'echo "T[$BASH_COMMAND]" >&2' DEBUG; `
	for _, tc := range []struct{ name, src, want string }{
		{"two redirections", pre + `echo a 2>/dev/null 3>/dev/null`, "T[echo a 2> /dev/null 3> /dev/null]\na\n"},
		{"a compound's", pre + `{ echo a; } 3>/dev/null`, "T[echo a]\na\n"},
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
