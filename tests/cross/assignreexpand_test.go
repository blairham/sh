// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package cross_test

import (
	"testing"

	"github.com/blairham/sh/internal/dialecttest"
	"github.com/blairham/sh/interp"
)

// **A fired `=` expands its brackets again for the store in bash and zsh, and
// not in ksh93.** Measured 2026-12-25 under `-c` on bash 5.3.20, bash 3.2.57,
// zsh 5.9.3 and ksh93u+ 2012-08-01, each substitution writing `s` to stderr.
// The rows hold the brackets fixed and move only whether the store happens;
// `:-` and an element that is set are the controls (#7664).
func TestAFiredAssignReexpandsItsBrackets(t *testing.T) {
	const s = `$(echo s >&2; echo 1)`
	rows := []struct {
		src            string
		ksh, bash, zsh string
	}{
		{`echo ${x[` + s + `]:=v}`, "s\nv\n", "s\ns\nv\n", "s\ns\nv\n"},
		{`typeset -A x; echo ${x[` + s + `]:=v}`, "s\nv\n", "s\ns\nv\n", "s\ns\nv\n"},
		{`i=1; echo ${x[$((i++))]:=v} $i`, "v 2\n", "v 3\n", "v 3\n"},
		{`x=(a b); echo ${x[` + s + `]:=v}`, "s\nb\n", "s\nb\n", "s\na\n"},
		{`echo ${x[` + s + `]:-v}`, "s\nv\n", "s\nv\n", "s\nv\n"},
	}
	for _, c := range rows {
		for name, want := range map[string]string{"ksh": c.ksh, "bash": c.bash, "zsh": c.zsh} {
			out, _, err := presets[name].Combined(t,
				dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, c.src+"\n")
			if err != nil {
				t.Fatal(err)
			}
			if out != want {
				t.Errorf("%s: %s: got %q, want %q", name, c.src, out, want)
			}
		}
	}
	// zsh's own spellings of a store: the always operator, a flag group on
	// the value, and a search flag naming the element.
	for _, c := range []struct{ src, want string }{
		{`echo ${x[` + s + `]::=v}`, "s\ns\nv\n"},
		{`echo ${(U)x[` + s + `]:=v}`, "s\ns\nV\n"},
		{`b=(x y); echo ${b[(r)$(echo s >&2; echo q)]:=V}; echo $b`, "s\ns\nV\nx y V\n"},
	} {
		out, _, err := presets["zsh"].Combined(t,
			dialecttest.Base{Dir: t.TempDir(), Route: interp.RouteCommandString}, c.src+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if out != c.want {
			t.Errorf("zsh: %s: got %q, want %q", c.src, out, c.want)
		}
	}
}
