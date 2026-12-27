// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestAListsReplacementKeepsOnlyWhatCannotChange: a span replacement over a
// list builds its pattern's options once and keeps them for the elements
// after, where nothing about the next element can change them (#6423). Each
// row is a way the kept options could be wrong, and each answer is real zsh
// 5.9.3's, measured 2026-12-27 under `LC_ALL=en_US.UTF-8`, `-f -c`.
//
//   - A non-ASCII element after an ASCII one: `?` is one character, and the
//     options kept from `ab` count bytes. Reused for `éb` they would leave
//     `\xc3X`.
//   - Elements of different lengths under `(#e)`: the matcher's state is
//     per subject, so a kept set must not carry the first element's.
//   - A replacement that runs something: it may move what the options read,
//     so they are built again for each element. `${IFS::=:}` makes `:` a
//     member of `[[:IFS:]]` for every element after the first, and options
//     kept from the first would not match it. (The first element itself is
//     not asserted: zsh reads the class after the replacement there and this
//     shell before, which is older than this change.)
func TestAListsReplacementKeepsOnlyWhatCannotChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		{
			`setopt extendedglob; a=(" x " "y " " z"); print -rl -- "${a[@]//((#s)[[:space:]]##|[[:space:]]##(#e))/}"`,
			"x\ny\nz\n",
		},
		{`b=(ab éb ab cb); print -r -- "${b[@]//?b/X}"`, "X X X X\n"},
		{
			`setopt extendedglob; c=("abcdef  " "x " "  q"); print -rl -- "<${^c[@]//[[:space:]]##(#e)/}>"`,
			"<abcdef>\n<x>\n<  q>\n",
		},
		{`setopt extendedglob; d=(aXb cXd); print -r -- "${d[@]//(#m)X/[$MATCH]}"`, "a[X]b c[X]d\n"},
		{`e=(aa ba ca); print -r -- "${e[@]/#a/Q}"`, "Qa ba ca\n"},
		{
			`setopt extendedglob; a=(1y:2 3y:4 5y:6); r=("${a[@]//(#b)(y|[[:IFS:]])/<${IFS::=:}>}"); print -r -- $r[2] $r[3]`,
			"3<:><:>4 5<:><:>6\n",
		},
	} {
		out, status := runZshUTF8Locale(t, "en_US.UTF-8", tc.src)
		if out != tc.want || status != 0 {
			t.Errorf("%s = %q at %d, want %q at 0", tc.src, out, status, tc.want)
		}
	}
}
