// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import (
	"fmt"
	"testing"
)

// U+F8F8 through U+F8FF are ordinary characters, written by (#) and kept by
// a value like any other. They were this interpreter's in-band marks once,
// and a value holding one lost it: `${(#):-63736}` was empty and `"a${x}b"`
// was `ab` (#7442). The neighbors on either side were never marks and are
// the control. Measured 2026-12-25 on zsh 5.9.2 under `-f` and
// `LANG=en_US.UTF-8`: for each code point N from U+F8F7 to U+F900,
// `x=${(#):-N}` is one character, the three bytes of N, and `"a${x}b"` is
// three.
func TestTheTopOfThePrivateUseAreaIsText(t *testing.T) {
	t.Parallel()
	for code := 0xF8F7; code <= 0xF900; code++ {
		want := string(rune(code))
		t.Run(fmt.Sprintf("U+%04X", code), func(t *testing.T) {
			t.Parallel()
			src := fmt.Sprintf(`x=${(#):-%d}; y=$'\u%04x'; z="a${y}b"
print -rn -- "${#x} ${#y} ${#z} $x $y $z"`, code, code)
			out, _, errs := runZshUTF8(t, src)
			if w := fmt.Sprintf("1 1 3 %s %s a%sb", want, want, want); out != w || errs != "" {
				t.Errorf("got %q, %q, want %q", out, errs, w)
			}
		})
	}
}
