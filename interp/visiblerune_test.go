// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "testing"

// A character decoded under a UTF-8 locale is written as itself where it
// prints and in an escaped form where it does not (#6725). See visibleRune.
// The backslash is built rather than written, so no escape in this file can be
// read as anything but the text it is.
func TestAVisibleRuneEscapesWhatDoesNotPrint(t *testing.T) {
	bs := string(rune(92))
	for _, c := range []struct {
		r    rune
		want string
	}{
		{0x80, bs + "M-^@"},
		{0x85, bs + "M-^E"},
		{0x9f, bs + "M-^_"},
		{0xad, bs + "M--"},
		{0x378, bs + "u0378"},
		{0x200b, bs + "u200b"},
		{0x2028, bs + "u2028"},
		{0xfeff, bs + "ufeff"},
		{0xffff, bs + "uffff"},
		{0x1fffe, bs + "U0001fffe"},
		{0xa0, string(rune(0xa0))},
		{0x3000, string(rune(0x3000))},
		{0x61c, string(rune(0x61c))},
		{0xe000, string(rune(0xe000))},
		{0xe0001, string(rune(0xe0001))},
		{0x1f600, string(rune(0x1f600))},
		{'a', "a"},
		{0x1b, "^["},
	} {
		if got := visibleRune(c.r); got != c.want {
			t.Errorf("U+%04X: got %q, want %q", c.r, got, c.want)
		}
	}
}
