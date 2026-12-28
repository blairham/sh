// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration's plain words expand ahead of its prefix and its assignment
// operands, wherever each is written. Measured 2026-12-28 on ksh93u+
// 2012-08-01 (`/bin/ksh`), five runs each from `-c` and from a script file
// under `env -i PATH=/usr/bin:/bin LC_ALL=C` (#8100). See
// interp/declarationplainwordsahead.go.
func TestADeclarationsPlainWordsExpandFirst(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src, want string
		status    int
	}{
		// The minimal pair: either order, W first.
		{`typeset c=$(echo A >&2) $(echo W >&2)w`, "W\nA\n", 0},
		{`typeset $(echo W >&2)w c=$(echo A >&2)`, "W\nA\n", 0},
		{`typeset a$(echo W1 >&2) c=$(echo A >&2) x$(echo W2 >&2)`, "W1\nW2\nA\n", 0},
		{
			`typeset c=$(echo A >&2) d=$(echo B >&2) $(echo W >&2)w e=$(echo C >&2) $(echo X >&2)x`,
			"W\nX\nA\nB\nC\n", 0,
		},
		// A compound operand waits with the others, at its turn among them.
		{`typeset c=(x=$(echo A >&2)) d=$(echo B >&2) $(echo W >&2)w`, "W\nA\nB\n", 0},
		{`typeset d=$(echo B >&2) c=(x=$(echo A >&2)) $(echo W >&2)w`, "W\nB\nA\n", 0},
		// Ahead of the prefix too, and of the store the operand makes.
		{`v=$(echo P >&2) typeset c=$(echo A >&2) $(echo W >&2)w`, "W\nP\nA\n", 0},
		{`c=x; typeset c=$(echo A >&2) $(echo "W$c" >&2)w`, "Wx\nA\n", 0},
		{`export c=$(echo A >&2) $(echo W >&2)w`, "W\nA\n", 0},
		{`readonly c=$(echo A >&2) $(echo W >&2)w`, "W\nA\n", 0},
		{`function f { typeset c=$(echo A >&2) $(echo W >&2)w; }; f`, "W\nA\n", 0},
		{`typeset c=$(echo A >&2) $(echo W >&2)w 2>$(echo R >&2; echo /dev/null)`, "W\nA\nR\n", 0},
		{
			`set -x; typeset c=$(echo A >&2) $(echo W >&2)w; set +x`,
			"+ echo W\n+ 1>& 2\nW\n+ echo A\n+ 1>& 2\nA\n+ c=''\n+ typeset c w\n", 0,
		},
		// A plain word that fails stops the command before any operand.
		{`typeset c=$(echo A >&2) w$(echo W >&2) ${u?gone}; echo after`, "W\nksh: u: gone\n", 1},
		{`command typeset c=$(echo A >&2) $((1/0)); echo after`, "ksh: 1/0: divide by zero\n", 1},
		{`set -x; v=1 typeset c=1 ${u?gone}; echo after`, "ksh: u: gone\n", 1},
		// An operand only as written: these keep the written order.
		{`typeset "c=$(echo A >&2)" $(echo W >&2)w`, "A\nW\n", 0},
		{`t=typeset; $t c=$(echo A >&2) $(echo W >&2)w`, "A\nW\n", 0},
		{`echo c=$(echo A >&2) $(echo W >&2)w`, "A\nW\nc= w\n", 0},
	} {
		out, st, _ := preset.Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if out != c.want || st != c.status {
			t.Errorf("%q:\n got %q, status %d\nwant %q, status %d", c.src, out, st, c.want, c.status)
		}
	}
}
