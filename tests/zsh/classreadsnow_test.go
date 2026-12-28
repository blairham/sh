// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// TestAClassReadsItsParameterWhenACharacterIsTested: `[[:IFS:]]`,
// `[[:IFSSPACE:]]` and `[[:WORD:]]` read `$IFS` and `$WORDCHARS` as they
// stand when a character is tested, so a span replacement that assigns one
// moves the answer for every character tested after it (#7991). Each answer
// is real zsh 5.9.3's, measured 2026-12-28 under `LC_ALL=en_US.UTF-8`,
// `-f -c`, five runs per row, all identical.
//
// Two orders meet here. A replacement that reports nothing is read once,
// before the walk, so even the first character sees its assignment; one that
// reports a match is read after each match, so the first match sees the old
// value and the rest the new. The control rows pin the other half of each
// pair: the same subject with the assignment made before the expansion, and
// a replacement that assigns nothing.
func TestAClassReadsItsParameterWhenACharacterIsTested(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ src, want string }{
		// Read before the walk: the space is no longer a separator.
		{`s="1 2:3"; print -r -- ${s//[[:IFS:]]/${IFS::=:}}`, "1 2:3\n"},
		// The control: the same final IFS, assigned beforehand.
		{`IFS=:; s="1 2:3"; print -r -- ${s//[[:IFS:]]/:}`, "1 2:3\n"},
		// And a replacement that assigns nothing reads the default.
		{`s="1 2:3"; print -r -- ${s//[[:IFS:]]/:}`, "1:2:3\n"},
		// Read after each match: the first space, then the colon, and not
		// the second space.
		{
			`setopt extendedglob; s="1 2:3 4"; print -r -- ${s//(#b)([[:IFS:]])/<${IFS::=:}>}`,
			"1<:>2<:>3 4\n",
		},
		{
			`setopt extendedglob; s="1 2:3 4"; print -r -- ${s//(#m)[[:IFS:]]/<$MATCH${IFS::=:}>}`,
			"1< :>2<::>3 4\n",
		},
		// The whitespace half follows IFS too.
		{`s="a b"; print -r -- ${s//[[:IFSSPACE:]]/X${IFS::=:}}`, "a b\n"},
		// And WORDCHARS, both ways round.
		{`s="1-2@3-4"; WORDCHARS=; print -r -- ${s//[^[:WORD:]]/X${WORDCHARS::=-}}`, "1-2X-3-4\n"},
		{
			`setopt extendedglob; s="1-2@3-4"; WORDCHARS=; print -r -- ${s//(#b)([^[:WORD:]])/X${WORDCHARS::=-}}`,
			"1X-2X-3-4\n",
		},
		// Over a list, the first element as well as the rest.
		{
			`setopt extendedglob; a=(1y:2 3y:4); r=("${a[@]//(#b)(y|[[:IFS:]])/<${IFS::=:}>}"); print -r -- $r`,
			"1<:><:>2 3<:><:>4\n",
		},
		// Two arms that part only on how much to take: the written arm wins
		// once `:` is a separator, so the arm search must read the new
		// members rather than the ones it was prepared with.
		{
			`setopt extendedglob; s="1a:z"; print -r -- ${s//(#m)(1|[[:IFS:]]|[[:IFS:]]z)/<$MATCH${IFS::=:}>}`,
			"<1:>a<::>z\n",
		},
		// A run of separators after the assignment: the memo of what failed
		// to match under the old value must not answer under the new one.
		{
			`setopt extendedglob; s="x  y::z"; print -r -- ${s//(#m)([[:IFS:]]|y)##/<$MATCH${IFS::=:}>}`,
			"x<  y:><:::>z\n",
		},
	} {
		out, status := runZshUTF8Locale(t, "en_US.UTF-8", tc.src)
		if out != tc.want || status != 0 {
			t.Errorf("%s = %q at %d, want %q at 0", tc.src, out, status, tc.want)
		}
	}
}
