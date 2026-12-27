// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestAnIntegerLineOfPlainNamesAnswersAsZshDoes runs `integer` lines of plain
// names, which the plain-builtin route takes (#6423): a fresh name, a nested
// call shadowing the caller's, a name the caller set, a readonly name, a
// function named `integer` (which the word does not call, since in zsh it is
// a reserved word), and a declaration at the top level.
//
// Measured 2026-12-26 on zsh 5.9.3 under `env -i PATH=/usr/bin:/bin zsh -f -c`.
func TestAnIntegerLineOfPlainNamesAnswersAsZshDoes(t *testing.T) {
	const src = `f() { integer a b; a=2+3; print -r -- "$a:$b"; typeset -p a b; }
f; print -r -- "${a-unset}"
g() { integer i; i=7; h; print -r -- "$i"; }; h() { integer i; i+=1; print -r -- "h$i"; }; g
x=4; k() { integer x; print -r -- "<$x>"; x=x+1; print -r -- "<$x>"; }; k; print -r -- "$x"
readonly ro=1; m() { integer ro; print -r -- "m$? $ro"; }; m
integer() { print -r -- "fn $*"; }; n() { integer q; }; n; unfunction integer
integer top; top=3*3; typeset -p top
`
	const want = `5:0
typeset -i a=5
typeset -i b=0
unset
h1
7
<0>
<1>
4
m0 0
typeset -i top=9
`
	if got, st := runZshOnPath(t, t.TempDir(), src); got != want || st != 0 {
		t.Errorf("got (status %d):\n%s\nwant (status 0):\n%s", st, got, want)
	}
}
