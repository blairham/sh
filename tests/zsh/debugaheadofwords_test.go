// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A simple command's DEBUG trap fires ahead of its words' expansion, so the
// action cannot see what the expansion did. Measured 2026-12-28 on zsh 5.9.3,
// `-c`, five runs a row, every run identical (#8001). See
// interp.Semantics.DebugTrapFiresOnceTheWordsAreExpanded.
func TestADebugTrapFiresAheadOfTheWords(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"a word", `i=0; trap 'echo "T i=$i"' DEBUG; echo $((i+=1))`, "T i=0\n1\n"},
		{"assignments alone", `i=0; trap 'echo "T i=$i x=$x"' DEBUG; x=$((i+=1))`, "T i=0 x=\n"},
		// The second firing is the function body's own command.
		{"a function's argument", `i=0; f() { :; }; trap 'echo "T i=$i"' DEBUG; f $((i+=1))`, "T i=0\nT i=1\n"},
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
