// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// `${a[@]:=word}` firing on a name that is not an associative array is a bad
// subscript in bash, given up at the status a refused store settles at, and a
// store at the array's base in ksh93 and zsh.
//
// Measured 2026-12-02 on bash 5.3.20, ksh93u+ and zsh 5.9.2, see
// Semantics.ExpansionStoreToTheWholeArrayIsRefused (#7479).
func TestAnExpansionStoreToTheWholeArray(t *testing.T) {
	for _, tc := range []struct {
		dialect string
		route   interp.Route
		src     string
		want    string
	}{
		{"bash", interp.RouteScriptFile, ": ${a[@]:=x}; echo same\necho next=$?\n", "next=2\n"},
		{"bash", interp.RouteScriptFile, ": ${a[*]=x}; echo same\necho next=$?\n", "next=2\n"},
		{"bash", interp.RouteScriptFile, "c=; x=${c[@]:=v}; echo same\necho next=$? c=$c\n", "next=2 c=\n"},
		{"bash", interp.RouteCommandString, ": ${a[@]:=x}; echo same\necho next=$?\n", "next=1\n"},
		{"bash", interp.RouteScriptFile, "a=(1); : ${a[-5]:=x}; echo same\necho next=$?\n", "next=2\n"},
		{"ksh", interp.RouteScriptFile, `echo "<${a[@]:=x}>"; typeset -p a` + "\n", "<x>\na=x\n"},
		{"ksh", interp.RouteScriptFile, `c=""; : ${c[@]:=x}; echo "c=$c"` + "\n", "c=x\n"},
		{"zsh", interp.RouteScriptFile, `echo "<${a[@]:=x}>"; typeset -p a` + "\n", "<x>\ntypeset -a a=( x )\n"},
		// The controls: arrays the test does not fire on.
		{"bash", interp.RouteScriptFile, `a=(1); : ${a[@]:=x}; echo "v=${a[@]}"` + "\n", "v=1\n"},
		{"zsh", interp.RouteScriptFile, `a=(""); : ${a[@]:=x}; echo "n=${#a[@]} v=${a[@]}"` + "\n", "n=1 v=\n"},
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
