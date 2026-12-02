// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A `-n` over a frozen name is refused over the target it would aim at first —
// the value written, or else the value the name holds — where that is no
// possible target, and over the freeze otherwise, or where the declaration
// makes a binding of its own.
//
// Measured 2026-12-02 on bash 5.3.20, from a script file and under `-c`
// (#7486).
func TestAValuelessReferenceOverAFrozenNameReportsTheHeldTargetFirst(t *testing.T) {
	for _, tc := range []struct {
		src, said string
	}{
		{"readonly b=1; typeset -n b", "`1': invalid variable name for name reference"},
		{"readonly b=1; declare -n b", "`1': invalid variable name for name reference"},
		{"readonly b=1; typeset -gn b", "`1': invalid variable name for name reference"},
		{"readonly b='a b'; typeset -n b", "`a b': invalid variable name for name reference"},
		{"readonly b=1; typeset -n b=1x", "`1x': invalid variable name for name reference"},
		// The controls: a held name, nothing held, a good value of its own,
		// a binding of its own and a frozen reference are all the freeze.
		{"readonly b=x; typeset -n b", "b: readonly variable"},
		{"readonly b; typeset -n b", "b: readonly variable"},
		{"readonly b=1; typeset -n b=c", "b: readonly variable"},
		{"readonly b=1; f() { typeset -n b; }; f", "b: readonly variable"},
		{"v=1; declare -rn b=v; declare -n b", "b: readonly variable"},
	} {
		for _, route := range []interp.Route{interp.RouteScriptFile, interp.RouteCommandString} {
			t.Run(tc.src, func(t *testing.T) {
				out, _, err := presets["bash"].Combined(t,
					dialecttest.Base{Dir: t.TempDir(), Route: route},
					tc.src+"\necho st=$?\ndeclare -p b\n")
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out, tc.said) || !strings.Contains(out, "st=1\n") {
					t.Errorf("answered %q, want %q at 1", out, tc.said)
				}
				if strings.Contains(out, "declare -n") != strings.Contains(tc.src, "-rn") {
					t.Errorf("answered %q, want b a reference only where it was one", out)
				}
			})
		}
	}
}
