// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// A `for` loop over a readonly name is refused, and in bash the refusal ends
// the loop and nothing else: the body does not run, the loop's status is 1,
// and the same line carries on. The other shells end the script.
//
// Measured 2026-12-02 on bash 5.3.20, ksh93u+, zsh 5.9.2 and dash, from a
// script file and under `-c` (#7481).
func TestALoopOverAReadonlyName(t *testing.T) {
	for _, tc := range []struct {
		dialect string
		route   interp.Route
		src     string
		want    string
	}{
		{"bash", interp.RouteScriptFile, "readonly a; for a in 1 2; do echo body; done; echo after st=$?\necho next=$?\n", "after st=1\nnext=0\n"},
		{"bash", interp.RouteCommandString, "readonly a; for a in 1; do echo body; done; echo after st=$?\n", "after st=1\n"},
		{"bash", interp.RouteScriptFile, "readonly a; for a in 1; do echo body; done && echo and || echo or\n", "or\n"},
		{"bash", interp.RouteScriptFile, "f() { readonly a; for a in 1; do echo body; done; echo inf st=$?; }; f; echo out=$?\n", "inf st=1\nout=0\n"},
		{"bash", interp.RouteScriptFile, "readonly a; (for a in 1; do echo body; done; echo sub); echo s=$?\n", "sub\ns=0\n"},
		// The controls: an empty list stores nothing, a plain assignment
		// still gives up the line, and the shells that end the script do.
		{"bash", interp.RouteScriptFile, "readonly a; for a in; do echo body; done; echo after st=$?\n", "after st=0\n"},
		{"bash", interp.RouteScriptFile, "readonly a; a=1; echo same\necho next=$?\n", "next=1\n"},
		{"ksh", interp.RouteScriptFile, "readonly a; for a in 1; do echo body; done; echo after\necho next\n", ""},
		{"zsh", interp.RouteScriptFile, "readonly a; for a in 1; do echo body; done; echo after\necho next\n", ""},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t,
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
