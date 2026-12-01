// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// A prefix in front of a `function`-form call makes a cell of the call's own,
// over a readonly name too: exported, writable, unsettable, and the frozen
// name outside is as it was afterwards. A POSIX-form call's prefix persists
// and is refused as the assignment it is (#6969). Measured 2026-10-27 and
// 2026-12-01 on ksh93u+ 2012-08-01, `-c`.
func TestAPrefixToAKeywordCallIsAFreshCellOverAReadonlyName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{
			`typeset -r v=x; function g { typeset -p v; echo $v; }; v=ab g; typeset -p v`,
			"typeset -x v=ab|ab|typeset -r v=x|",
		},
		{`typeset -r v=x; function g { v=cd; echo $v; }; v=ab g; echo $v`, "cd|x|"},
		{`typeset -r v=x; function g { unset v; echo "u=${v-unset}"; }; v=ab g; echo $v`, "u=unset|x|"},
		{`readonly v=x; function g { echo $v; }; v=ab g; echo st=$?`, "ab|st=0|"},
	} {
		out, _ := runKshWithPrelude(t, tc.src)
		if got := strings.ReplaceAll(out, "\n", "|"); got != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
	// The POSIX-form call is still refused.
	out, _ := runKshWithPrelude(t, `typeset -r v=x; g() { :; }; v=ab g; echo after`)
	if !strings.Contains(out, "read only") {
		t.Errorf("the POSIX-form call was not refused: %q", out)
	}
}
