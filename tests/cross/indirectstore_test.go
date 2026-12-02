// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// `${!r:=word}` stores through the indirection, on the name `r` holds, so a
// readonly target refuses it at the status a refused expansion store settles
// at, and a target that is no name is `X: invalid variable name` at 1.
//
// Measured 2026-12-02 on bash 5.3.20 from a script file and under `-c`
// (#7480).
func TestAnIndirectExpansionStoreLandsOnTheTarget(t *testing.T) {
	for _, tc := range []struct {
		route interp.Route
		src   string
		want  string
	}{
		{interp.RouteScriptFile, "r=a; : ${!r:=y}; echo \"r=$r a=$a\"\n", "r=a a=y\n"},
		{interp.RouteScriptFile, "r=a; a=; : ${!r:=y}; echo \"a=$a\"\n", "a=y\n"},
		{interp.RouteScriptFile, "r=a; declare -i a; : ${!r:=1+2}; echo \"a=$a\"\n", "a=3\n"},
		{interp.RouteScriptFile, "r=a; echo \"<${!r:=y}>\"\n", "<y>\n"},
		{interp.RouteScriptFile, "r=a; readonly a; : ${!r:=y}; echo same\necho next=$?\n", "next=2\n"},
		{interp.RouteScriptFile, "r=a; readonly a; : ${!r=y}; echo same\necho next=$?\n", "next=2\n"},
		{interp.RouteCommandString, "r=a; readonly a; : ${!r:=y}; echo same\necho next=$?\n", "next=1\n"},
		{interp.RouteScriptFile, "r='a[1]'; : ${!r:=y}; echo same\necho next=$? a1=${a[1]}\n", "next=1 a1=\n"},
		{interp.RouteScriptFile, "r=1; set --; : ${!r:=y}; echo same\necho next=$? 1=$1\n", "next=1 1=\n"},
		// The controls: a set target is not stored to.
		{interp.RouteScriptFile, "r=a; a=1; : ${!r:=y}; echo \"a=$a\"\n", "a=1\n"},
		{interp.RouteScriptFile, "r=a; a=; : ${!r=y}; echo \"a=<$a>\"\n", "a=<>\n"},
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

// The wording of that last refusal is the indirection's own.
func TestAnIndirectExpansionStoreToANonNameSaysSo(t *testing.T) {
	out, _, err := presets["bash"].Combined(t,
		dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, "r='a[1]'; : ${!r:=y}\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "a[1]: invalid variable name"; !strings.Contains(out, want) {
		t.Errorf("said %q, want it to hold %q", out, want)
	}
}
