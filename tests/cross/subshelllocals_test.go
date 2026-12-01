// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
)

// A declaration inside a `( … )` in a `function`-keyword call leaves an
// empty, unfrozen local of that name in the call in ksh93, which runs the
// parentheses in its own process; every other shell runs them in a child and
// nothing reaches the caller (#6489). Measured 2026-12-01 under `-c` against
// GNU bash 5.3.20, zsh 5.9.2, ksh93u+ 2012-08-01 and dash.
// Semantics.SubshellDeclarationLeavesAnEmptyLocal has the rest of the rows.
func TestADeclarationInAnUnforkedSubshellLeavesAnEmptyLocal(t *testing.T) {
	const keyword = `x=0; function f { (readonly x); echo "in=${x-u}"; x=1; echo "in2=$x"; }; f; echo "top=$x"`
	const posix = `x=0; f() { (readonly x); echo "in=${x-u}"; x=1; }; f; echo "top=$x"`
	for _, c := range []struct{ dialect, src, want string }{
		{"ksh", keyword, "in=u in2=1 top=0"},
		{"ksh", `x=0; function f { : $(typeset x=9); echo "in=${x-u}"; }; f; echo "top=$x"`, "in=u top=0"},
		{"ksh", `function f { (typeset y=9); y=2; }; f; echo "top=${y-u}"`, "top=u"},
		{"ksh", `x=0; function f { typeset x=9 | :; echo "in=${x-u}"; }; f`, "in=0"},
		{"ksh", `x=0; f() { (typeset x=9); echo "in=${x-u}"; }; f`, "in=0"},
		{"bash", keyword, "in=0 in2=1 top=1"},
		{"zsh", keyword, "in=0 in2=1 top=1"},
		{"dash", posix, "in=0 top=1"},
		{"ash", posix, "in=0 top=1"},
	} {
		out, _, err := presets[c.dialect].Combined(t, dialecttest.Base{Dir: t.TempDir()}, c.src)
		if err != nil {
			t.Fatalf("%s: %s: %v", c.dialect, c.src, err)
		}
		if got := strings.Join(strings.Fields(out), " "); got != c.want {
			t.Errorf("%s: %s\n got %q\nwant %q", c.dialect, c.src, got, c.want)
		}
	}
}
