// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration's words expand in the order they are written. Measured
// 2026-12-28 on zsh 5.9.3, five runs each from `-c` and from a script file:
// the contrast to the dialect that expands its plain words first (#8100). See
// interp/declarationplainwordsahead.go.
func TestADeclarationsWordsExpandInWrittenOrder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ src, want string }{
		{`typeset c=$(echo A >&2) $(echo W >&2)w`, "A\nW\n"},
		{`typeset a$(echo W1 >&2) c=$(echo A >&2) x$(echo W2 >&2)`, "W1\nA\nW2\n"},
		{`typeset c=(x=$(echo A >&2)) d=$(echo B >&2) $(echo W >&2)w`, "A\nB\nW\n"},
		{`v=$(echo P >&2) typeset c=$(echo A >&2) $(echo W >&2)w`, "P\nA\nW\n"},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != 0 {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status 0", c.src, out, st, c.want)
		}
	}
}
