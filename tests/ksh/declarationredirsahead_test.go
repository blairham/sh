// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// Every word of a declaration expands before its redirections open, an
// assignment operand among them, though the store is made ahead of them
// (Semantics.DeclarationStoredBeforeTheRedirections). Measured 2026-12-28 on
// ksh93u+ 2012-08-01 (`/bin/ksh`), five runs each from `-c` and from a script
// file: the contrast to the dialect that opens them at the first assignment
// operand (#8089). See interp/declarationredirsahead.go.
func TestADeclarationsWordsExpandBeforeItsRedirections(t *testing.T) {
	t.Parallel()
	const div = "ksh: 1/0: divide by zero\n"
	for _, c := range []struct {
		src, want string
		status    int
	}{
		{"typeset c=$((1/0)) 2>/dev/null; echo after", div, 1},
		{"v=$((1/0)) typeset c=1 2>/dev/null; echo after", div, 1},
		{"typeset -a c=($((1/0))) 2>/dev/null; echo after", div, 1},
		{`typeset c=$(echo s >&2) 2>/dev/null; echo "c=[$c]"`, "s\nc=[]\n", 0},
		{`typeset c=$([ -e f ] && echo yes || echo no) >f; echo "c=[$c]"`, "c=[no]\n", 0},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != c.status {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status %d", c.src, out, st, c.want, c.status)
		}
	}
}
