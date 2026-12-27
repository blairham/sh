// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A negative offset on the positional list that reaches back past `$1` stops
// at `$1`; only an offset written as 0 reaches `$0`. The sign decides.
//
// Measured 2026-12-27 on zsh 5.9.3, `-c` after `set -- p q r`, three runs a
// row, identical every run (#7862). bash 5.3.20 and ksh93u+ reach `$0` on the
// same offsets. See interp.Semantics.NegativePositionalOffsetStopsAtTheFirst.
func TestANegativePositionalOffsetStopsAtTheFirst(t *testing.T) {
	const set = `set -- p q r; `
	for _, c := range []struct{ name, src, want string }{
		{"one past the first", set + `print -r -- "<${@: -4}>"`, "<p q r>\n"},
		{"well past the first", set + `print -r -- "<${@: -5}>"`, "<p q r>\n"},
		{"with a length", set + `print -r -- "<${@: -4:1}>"`, "<p>\n"},
		{"far past, with a length", set + `print -r -- "<${@: -9:2}>"`, "<p q>\n"},
		{"star", set + `print -r -- "<${*: -4}>"`, "<p q r>\n"},
		{"a negative length", set + `print -r -- "<${@: -4:-1}>"`, "<p q>\n"},
		{"inside a function", `f(){ print -r -- "<${@: -3}><${@: -3:1}>"; }; f a b`, "<a b><a>\n"},
		// The end is counted over the parameters too, so the refusal names
		// the same numbers it does without the clamp.
		{
			"an end behind the start",
			set + `print -r -- "<${@: -5:-4}>" 2>&1; print after`,
			"zsh:1: substring expression: -1 < 0\n",
		},
		// Controls: an offset that lands on `$1` and an offset written as 0.
		{"exactly the first", set + `print -r -- "<${@: -3}>"`, "<p q r>\n"},
		{"zero still names the shell", set + `[[ ${@:0:1} == $0 ]] && print zero`, "zero\n"},
		{"zero, then the rest", set + `a=("${@:0}"); print -r -- $#a ${a[2,-1]}`, "4 p q r\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
