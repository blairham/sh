// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"strings"
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// `${m[@]:=word}` firing on a name declared a table stores a key named `@`
// in bash, refuses the slice and ends the input in zsh, and writes the first
// key in ksh93, which spins instead on a table with no key at all.
//
// Measured 2026-12-25 on bash 5.3.20, ksh93u+ and zsh 5.9.3 from a script
// file, see Semantics.ExpansionStoreToTheWholeTable (#7549).
func TestAnExpansionStoreToTheWholeTable(t *testing.T) {
	for _, tc := range []struct {
		dialect string
		src     string
		want    string
		status  int
	}{
		{"bash", `declare -A h; : ${h[@]:=x}; echo "v=${h[@]} n=${#h[@]} k=${!h[@]}"`, "v=x n=1 k=@\n", 0},
		{"bash", `declare -A h; echo "<${h[*]:=y}>"; echo "k=${!h[@]}"`, "<y>\nk=*\n", 0},
		{"bash", `declare -A h; : ${h[@]=z}; echo "k=${!h[@]} v=${h[@]}"`, "k=@ v=z\n", 0},
		{"bash", `declare -A g=([a]=""); echo "<${g[@]:=w}>"; echo "n=${#g[@]} v=${g[@]}"`, "<w>\nn=2 v=w \n", 0},
		{"zsh", "typeset -A h; echo before; : ${h[@]:=x}; echo after\n", "before\n", 1},
		{"zsh", "typeset -A h; : ${h[@]::=x}; echo after\n", "", 1},
		{"ksh", `typeset -A h=([b]=1 [a]=""); : ${h[@]:=x}; typeset -p h`, "typeset -A h=([a]=x [b]=1)\n", 0},
		{"ksh", `typeset -A h=([k]=""); : ${h[@]:=x}; typeset -p h`, "typeset -A h=([k]=x)\n", 0},
		// The controls: tables the test does not fire on.
		{"bash", `declare -A m=([a]=1); : ${m[@]:=w}; echo "k=${!m[@]}"`, "k=a\n", 0},
		{"zsh", "typeset -A h; h=(k ''); : ${h[@]:=x}; typeset -p h\n", "typeset -A h=( [k]='' )\n", 0},
		{"ksh", `typeset -A h=([a]=1 [b]=""); : ${h[@]:=x}; typeset -p h`, "typeset -A h=([a]=1 [b]='')\n", 0},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, st, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, "exec 2>/dev/null\n"+tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want || st != tc.status {
				t.Errorf("answered %q at %d, want %q at %d", out, st, tc.want, tc.status)
			}
		})
	}
}

// The refusal's own sentence, which the table above sends away.
func TestAnExpansionStoreToTheWholeTableIsASliceInZsh(t *testing.T) {
	out, _, err := presets["zsh"].Combined(t,
		dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, "typeset -A h; : ${h[@]:=x}\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "h: attempt to set slice of associative array") {
		t.Errorf("answered %q, want the slice refusal", out)
	}
}

// `${d[@]:-def}` over a scalar reads the scalar's one value, so an empty one
// fires in every dialect — where an array of one empty element still does
// not fire in zsh, which counts the elements.
//
// Measured 2026-12-25 on bash 5.3.20, ksh93u+ and zsh 5.9.3 from a script
// file (#7547).
func TestTheWholeArrayColonOverAnEmptyScalar(t *testing.T) {
	for _, d := range []string{"bash", "ksh", "zsh"} {
		for _, tc := range []struct{ src, want string }{
			{`d=""; echo "<${d[@]:-def}>"`, "<def>\n"},
			{`d=""; echo "<${d[*]:-def}>"`, "<def>\n"},
			{`d=""; echo "<${d[@]:+alt}>"`, "<>\n"},
			{`d=v; echo "<${d[@]:-def}>"`, "<v>\n"},
		} {
			t.Run(d+"/"+tc.src, func(t *testing.T) {
				out, _, err := presets[d].Combined(t,
					dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, "exec 2>/dev/null\n"+tc.src+"\n")
				if err != nil {
					t.Fatal(err)
				}
				if out != tc.want {
					t.Errorf("answered %q, want %q", out, tc.want)
				}
			})
		}
	}
	for _, tc := range []struct{ dialect, src, want string }{
		{"zsh", `d=""; : ${d[@]:=x}; echo "d=$d"`, "d=x\n"},
		{"ksh", `d=""; : ${d[@]:=x}; echo "d=$d"`, "d=x\n"},
		// The control: an array of one empty element is a value in zsh.
		{"zsh", `a=(""); echo "<${a[@]:-def}>"`, "<>\n"},
	} {
		t.Run(tc.dialect+"/"+tc.src, func(t *testing.T) {
			out, _, err := presets[tc.dialect].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteScriptFile}, "exec 2>/dev/null\n"+tc.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("answered %q, want %q", out, tc.want)
			}
		})
	}
}
