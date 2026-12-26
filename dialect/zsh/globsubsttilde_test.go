// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import "testing"

// Under `globsubst` the `~` an unquoted expansion's value begins with is a
// tilde, wherever that expansion begins a word — an assignment's value, a plain
// argument, an array element, a `[[ ]]` operand on either side, a `case` arm,
// a command substitution — and is text in the middle of one, inside quotes,
// and with the option off (#7774).
//
// Measured with zsh 5.9.3 (`env -i PATH=/usr/bin:/bin HOME=/h zsh -f`) over a
// script file, 2026-12-26: every row below is the reference's output.
func TestAGlobbedResultTakesTheTildeAtTheHeadOfAWord(t *testing.T) {
	src := `x='~' p='~/a' c='x:~/c' g='~/*'
setopt globsubst
y=$x; print -r -- "assign:$y"
y=$p; print -r -- "path:$y"
y=$c; print -r -- "colon:$y"
y=${x}; print -r -- "braced:$y"
typeset t=$x; print -r -- "typeset:$t"
print -r -- word $x $p
a=(1 $x); print -r -- "array:$a[2]"
y=$(print -r -- '~'); print -r -- "cmdsub:$y"
e=; y=$e$x; print -r -- "emptyhead:$y"
[[ $x == /h ]] && print lhs
[[ /h == $x ]] && print rhs
[[ /h/q == $g ]] && print rhstail
case /h in $x) print case;; esac
z='~+'; y=$z; [[ $y == "$PWD" ]] && print plus
y=pre$x; print -r -- "mid:$y"
print -r -- w=$x
y="$x"; print -r -- "quoted:$y"
unsetopt globsubst
y=$x; print -r -- "off:$y"
[[ /h == $x ]] || print offrhs
`
	want := "assign:/h\npath:/h/a\ncolon:x:/h/c\nbraced:/h\ntypeset:/h\nword /h /h/a\narray:/h\n" +
		"cmdsub:/h\nemptyhead:/h\nlhs\nrhs\nrhstail\ncase\nplus\nmid:pre~\nw=~\nquoted:~\noff:~\noffrhs\n"
	if got := runIdentity(t, src, "HOME=/h"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
