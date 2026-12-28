// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A `function` body reads past its callers' locals, so a self reference it
// declares refers to the shell's own name even where its caller holds a local
// of that name, and a write, an append, an unset, a `read`, an element or an
// arithmetic store through it reaches the shell's own name and outlives the
// calls. The caller's local is untouched. Measured 2026-12-28 against ksh93u+
// 2012-08-01 (`/bin/ksh`) from script files, five runs a row, every run
// identical. This shell left the shell's own name as it was (#7980).
//
// The rule is "the innermost seal decides where the shell's own name is
// held". The minimal pair is the first two rows: the same body writing the
// same value, kept where the caller has no local and lost where it has one.
func TestAWriteThroughASealedSelfReferenceReachesTheShellsOwnName(t *testing.T) {
	t.Parallel()
	const g = `function g { typeset x=L; f; echo "g=$x"; }; `
	for _, c := range []struct{ name, src, want string }{
		{"the pair: no local in the caller", `x=5; function g { typeset y=L; f; echo "g=$y"; }; function f { typeset -n x=x; x=7; }; g; echo "out=${x-unset}"`, "g=L\nout=7\n"},
		{"the pair: a local in the caller", `x=5; ` + g + `function f { typeset -n x=x; echo "in=$x"; x=7; }; g; echo "out=${x-unset}"`, "in=5\ng=L\nout=7\n"},
		{"read back in the call", `x=5; ` + g + `function f { typeset -n x=x; x=7; echo "in=$x"; }; g; echo "out=${x-unset}"`, "in=7\ng=L\nout=7\n"},
		{"unset", `x=5; ` + g + `function f { typeset -n x=x; echo "in=$x"; unset x; }; g; echo "out=${x-unset}"`, "in=5\ng=L\nout=unset\n"},
		{"unset then a write", `x=5; ` + g + `function f { typeset -n x=x; x=7; unset x; x=8; }; g; echo "out=${x-unset}"`, "g=L\nout=8\n"},
		{"an append", `x=5; ` + g + `function f { typeset -n x=x; x+=7; echo "in=$x"; }; g; echo "out=${x-unset}"`, "in=57\ng=L\nout=57\n"},
		{"through a second reference", `x=5; ` + g + `function f { typeset -n x=x; typeset -n z=x; z=7; }; g; echo "out=${x-unset}"`, "g=L\nout=7\n"},
		{"three calls deep", `x=5; function h { typeset x=H; g; echo "h=$x"; }; ` + g + `function f { typeset -n x=x; x=7; }; h; echo "out=${x-unset}"`, "g=L\nh=H\nout=7\n"},
		{"no global of the name", g + `function f { typeset -n x=x; echo "in=$x"; x=7; }; g; echo "out=${x-unset}"`, "in=\ng=L\nout=7\n"},
		{"read", `x=5; ` + g + `function f { typeset -n x=x; read x <<< r; }; g; echo "out=${x-unset}"`, "g=L\nout=r\n"},
		{"an element", `x=(a b); ` + g + `function f { typeset -n x=x; x[1]=Z; }; g; echo "out=${x[@]}"`, "g=L\nout=a Z\n"},
		{"an array literal", `x=5; ` + g + `function f { typeset -n x=x; x=(p q); }; g; echo "out=${x[@]}"`, "g=L\nout=p q\n"},
		{"an arithmetic store", `x=5; ` + g + `function f { typeset -n x=x; (( x = 9 )); }; g; echo "out=${x-unset}"`, "g=L\nout=9\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// A `function` body called by a `function` body that holds no local of a
// name, under a caller that does, sees and writes the shell's own name: the
// middle call already reads past the outer local, so there is nothing further
// to read past, and what the inner call writes is what the middle call sees
// and what outlives them both. Measured 2026-12-28 against ksh93u+ 2012-08-01
// (`/bin/ksh`) from script files, five runs a row, every run identical. This
// shell lost the inner write at the middle call's return (#7980).
//
// The minimal pair is the first two rows: the same inner write, seen by the
// middle call when the outer local is absent from it and when it is not.
func TestANestedSealedCallWritesTheShellsOwnName(t *testing.T) {
	t.Parallel()
	const h = `x=5; function h { typeset x=H; g; echo "h=$x"; }; `
	for _, c := range []struct{ name, src, want string }{
		{"the pair: the middle call holds a local", h + `function g { typeset x=G; f; echo "g=$x"; }; function f { echo "f=$x"; x=7; }; h; echo "out=${x-unset}"`, "f=5\ng=G\nh=H\nout=7\n"},
		{"the pair: the middle call holds none", h + `function g { f; echo "g=$x"; }; function f { echo "f=$x"; x=7; }; h; echo "out=${x-unset}"`, "f=5\ng=7\nh=H\nout=7\n"},
		{"unset", h + `function g { f; echo "g=$x"; }; function f { unset x; }; h; echo "out=${x-unset}"`, "g=\nh=H\nout=unset\n"},
		{"the middle call writes first", h + `function g { x=6; f; echo "g=$x"; }; function f { echo "f=$x"; x=7; }; h; echo "out=${x-unset}"`, "f=6\ng=7\nh=H\nout=7\n"},
		{"before and after a local in the middle call", h + `function g { f; typeset x=G; f; echo "g=$x"; }; function f { echo "f=$x"; x=$((x+1)); }; h; echo "out=${x-unset}"`, "f=5\nf=6\ng=G\nh=H\nout=7\n"},
		{"four calls deep", h + `function g { f; echo "g=$x"; }; function f { typeset x=F; e; echo "f=$x"; }; function e { echo "e=$x"; x=9; }; h; echo "out=${x-unset}"`, "e=5\nf=F\ng=9\nh=H\nout=9\n"},
		{"a self reference", h + `function g { f; echo "g=$x"; }; function f { typeset -n x=x; x=7; echo "in=$x"; }; h; echo "out=${x-unset}"`, "in=7\ng=7\nh=H\nout=7\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
