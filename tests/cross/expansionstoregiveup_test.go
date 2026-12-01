// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A store `${name:=word}` makes and a readonly name refuses gives up the line
// at 2 in bash where the give-up is settled by the input loop of a script file
// or of standard input, or by the end of a `( )` subshell, and at 1 where a
// `-c` string, a command substitution or `eval` settles it. A plain
// assignment's refusal is 1 everywhere.
//
// Measured 2026-12-01 on bash 5.3.20, see interp/expansionstoregiveup.go
// (#7198).
func TestARefusedExpansionStoreGivesUpAtTwo(t *testing.T) {
	for _, tc := range []struct {
		route interp.Route
		src   string
		want  string
	}{
		{interp.RouteScriptFile, "readonly a; : ${a:=x}; echo after\necho next=$?\n", "next=2\n"},
		{interp.RouteScriptFile, "readonly a; : ${a=x}\necho next=$?\n", "next=2\n"},
		{interp.RouteScriptFile, "declare -r -A h; : ${h[k]:=x}\necho next=$?\n", "next=2\n"},
		{interp.RouteStandardInput, "readonly a; : ${a:=x}\necho next=$?\n", "next=2\n"},
		{interp.RouteScriptFile, "readonly a; (: ${a:=x}); echo sub=$?\n", "sub=2\n"},
		{interp.RouteScriptFile, "readonly a; (trap 'echo t=$?' EXIT; : ${a:=x})\n", "t=2\n"},
		{interp.RouteCommandString, "readonly a; (: ${a:=x}); echo sub=$?\n", "sub=2\n"},
		// The controls: the boundaries that leave the refusal's own 1.
		{interp.RouteCommandString, "readonly a; : ${a:=x}\necho next=$?\n", "next=1\n"},
		{interp.RouteScriptFile, "readonly a; x=$(: ${a:=x}); echo cs=$?\n", "cs=1\n"},
		{interp.RouteScriptFile, "readonly a; eval ': ${a:=x}'; echo ev=$?\n", "ev=1\n"},
		{interp.RouteScriptFile, "readonly a; a=1\necho next=$?\n", "next=1\n"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			out, _, err := presets["bash"].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: tc.route}, "exec 2>/dev/null\n"+tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
