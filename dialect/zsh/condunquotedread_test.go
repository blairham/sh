// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh

import "testing"

// An unquoted bare read as a condition's operand is its value however it is
// spelled — holding a NUL, one of the expander's own marks, a space, nothing,
// an apostrophe or a star — with `globsubst` off and on. interp's
// plainUnsplitParamValue answers these without the full expansion where the
// option is off, and a value holding a byte of the expander's own is left to
// the full road; the NUL row is the one that says why (#6423).
//
// Measured with zsh 5.9.3 (`/opt/homebrew/bin/zsh -f`) over a script file,
// 2026-12-26: every row below is the reference's output.
func TestAnUnquotedReadInAConditionIsItsValue(t *testing.T) {
	src := `w=$(printf 'a\0b') m=$(printf 'a\357\267\250]b') s='a b' e= q="it's" g='*'
[[ $w == $w ]] && echo nul; [[ $m == $m ]] && echo mark; [[ $s == 'a b' ]] && echo space
[[ -z $e ]] && echo empty; [[ $q == "it's" ]] && echo quote; [[ $g == '*' ]] && echo star; [[ $g == x ]] || echo nostar
setopt globsubst; [[ $g == '*' ]] && echo gstar; [[ $s == 'a b' ]] && echo gspace
`
	want := "nul\nmark\nspace\nempty\nquote\nstar\nnostar\ngstar\ngspace\n"
	if got := runIdentity(t, src); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
