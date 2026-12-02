// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// Under the builtin `command`, a declaration operand a freeze refuses ends the
// ksh93 script only where it was written as an assignment word; an operand the
// utility reads itself is the builtin's and the word takes it, at 1.
//
// Measured 2026-12-02 on ksh93u+ from a script file and under `-c` (#7485).
func TestACommandWordTakesAFrozenOperandTheUtilityReads(t *testing.T) {
	for _, tc := range []struct {
		src, want string
	}{
		{`readonly b=1; command typeset "b=7"; echo st=$? b=$b`, "st=1 b=1\n"},
		{`readonly b=1; command typeset -n "b=x"; echo st=$? b=$b`, "st=1 b=1\n"},
		{`readonly b=1; command export "b=7"; echo st=$? b=$b`, "st=1 b=1\n"},
		{`readonly b=1; x="b=7"; command typeset $x; echo st=$? b=$b`, "st=1 b=1\n"},
		{`readonly b=1; command command typeset "b=7"; echo st=$? b=$b`, "st=1 b=1\n"},
		{`readonly b=1; function f { command typeset "b=7"; echo in st=$?; }; f; echo out=$?`, "in st=0\nout=0\n"},
		// The controls: an assignment word still ends the script, as does
		// the quoted operand without the word.
		{`readonly b=1; command typeset b=7; echo st=$? b=$b`, ""},
		{`readonly b=1; command readonly b=7; echo st=$? b=$b`, ""},
		{`readonly b=1; command typeset b+=7; echo st=$? b=$b`, ""},
		{`readonly b=1; typeset "b=7"; echo st=$? b=$b`, ""},
	} {
		for _, route := range []interp.Route{interp.RouteScriptFile, interp.RouteCommandString} {
			t.Run(tc.src, func(t *testing.T) {
				out, _, err := presets["ksh"].Combined(t,
					dialecttest.Base{Dir: t.TempDir(), Route: route}, "exec 2>/dev/null\n"+tc.src+"\n")
				if err != nil {
					t.Fatal(err)
				}
				if out != tc.want {
					t.Errorf("answered %q, want %q", out, tc.want)
				}
			})
		}
	}
}
