// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A slice of the positional list counts over `$0 $1 …` whatever else the
// expansion carries. The parameter decides: a flag, a subscript of the whole
// list, a nested substitution and a modifier range change nothing, and
// `argv` is the same list under another name.
//
// Measured 2026-12-27 on zsh 5.9.3, `-c` with `X` as `$0` after `set -- p q
// r`, five runs a row, identical every run (#7871). `a=(p q r)` with
// `"${(@)a:1}"` is `q r` in the same shell, which is the control.
func TestAPositionalSliceCountsFromZeroWhateverItCarries(t *testing.T) {
	const set = `set -- p q r; `
	for _, c := range []struct{ name, src, want string }{
		{"a flag", set + `print -r -- "<${(@)@:1}>"`, "<p q r>\n"},
		{"a flag, star", set + `print -rl -- ${(U)*:1}`, "P\nQ\nR\n"},
		{"nested, counted", set + `print -r -- ${#${(@)@:1}}`, "3\n"},
		{"nested, at zero", set + `print -r -- ${#${(@)@:0}}`, "4\n"},
		{"nested, with a length", set + `print -r -- "<${(@)${(@)@:1:2}}>"`, "<p q>\n"},
		{"nested, then subscripted", set + `print -r -- "<${${(@)@:1}[1]}>"`, "<p>\n"},
		{"a flag and a negative length", set + `print -r -- "<${(@)@:1:-1}>"`, "<p q>\n"},
		{"a flag, back past the first", set + `print -r -- "<${(@)@: -4}>"`, "<p q r>\n"},
		{"a modifier range", set + `print -r -- ${@:1:u}`, "P Q R\n"},
		{"a modifier range with a length", set + `print -r -- ${@:1:1:u}`, "P\n"},
		{"argv", set + `print -r -- "<${argv:1}>"`, "<p q r>\n"},
		{"argv, subscripted", set + `print -r -- "<${argv[@]:1}>"`, "<p q r>\n"},
		{"argv, a flag and a length", set + `print -r -- "<${(@)argv:1:-1}>"`, "<p q>\n"},
		{"argv, back past the first", set + `print -r -- "<${(@)argv: -4}>"`, "<p q r>\n"},
		{"argv, a modifier range", set + `print -r -- ${argv:1:t}`, "p q r\n"},
		{
			"argv, an end behind the start",
			set + `print -r -- "<${argv:0:-9}>" 2>&1`,
			"zsh:1: substring expression: -5 < 0\n",
		},
		// Offset 0 is the shell's own name, by every spelling.
		{"argv at zero", set + `a=("${(@)argv:0}"); [[ $a[1] == $0 ]] && print -r -- $#a ${a[2,-1]}`, "4 p q r\n"},
		{"a flag at zero", set + `a=("${(@)@:0}"); [[ $a[1] == $0 ]] && print -r -- $#a`, "4\n"},
		{"argv at zero, no parameters", `set --; [[ "${argv:0}" == $0 ]] && print zero`, "zero\n"},
		{"argv at zero in a function", `f(){ print -r -- "${argv:0}"; }; f a b`, "f a b\n"},
		// Controls: an ordinary array counts from its first element, and
		// the unflagged positional slice was already right.
		{"an array, flagged", `a=(p q r); print -r -- "<${(@)a:1}>"`, "<q r>\n"},
		{"an array, a modifier range", `a=(p q r); print -r -- ${a:0:2:u}`, "P Q\n"},
		{"unflagged", set + `print -r -- "<${@:1}>"`, "<p q r>\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
