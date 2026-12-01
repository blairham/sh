// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// A prefix in front of `typeset` in a `function`-form body is a local of the
// function (#7002), so over a readonly name it is a fresh cell: nothing is
// refused, the operands and the trace see it, and the frozen global is as it
// was afterwards. `export` and a POSIX-form body still refuse (#7010).
// Measured 2026-12-01 on ksh93u+ 2012-08-01, `-c`.
func TestAPrefixToALocalDeclarationIsAFreshCellOverAReadonlyName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{`readonly v=old; function f { v=new typeset y=1; echo "in v=$v"; }; f; echo "out v=$v"`, "in v=new|out v=old|"},
		{`readonly v=old; function f { v=new typeset y=$v; echo "y=$y"; }; f`, "y=new|"},
		{`readonly v=old; function f { v=new typeset y=1; v=again; echo "in v=$v"; }; f; echo "out v=$v"`, "in v=again|out v=old|"},
		{`readonly v=old; function f { v=new typeset y=1; typeset -p v; }; f`, "v=new|"},
		{`readonly v=old; function f { set -x; v=new typeset y=1; } 2>&1; f 2>&1`, "+ v=new|+ y=1|+ typeset y|"},
	} {
		out, _ := runKshWithPrelude(t, tc.src)
		if got := strings.ReplaceAll(out, "\n", "|"); got != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.src, got, tc.want)
		}
	}
	// The controls: `export` makes no local, and a POSIX-form body makes none.
	for _, src := range []string{
		`readonly v=old; function f { v=new export y=1; echo "in v=$v"; }; f; echo after`,
		`readonly v=old; f() { v=new typeset y=1; echo "in v=$v"; }; f; echo after`,
	} {
		out, _ := runKshWithPrelude(t, src)
		if !strings.Contains(out, "read only") || strings.Contains(out, "in v=new") {
			t.Errorf("%s was not refused: %q", src, out)
		}
	}
}
