// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A negative exponent is refused with an error token, and **where the right
// operand ends decides it**: the token starts at the first token written after
// the exponent, and where nothing is, at the exponent's own last token. It was
// found by searching the expression for the leaf's spelling, which named the
// first `1` in `1 + 2**-1` and could not name a parenthesis at all (#7970).
//
// The pair is `2**-1+1` and `1 + 2**-1`: the same leaf, and the one that is
// followed by text names the text while the other names the leaf. Measured
// 2026-12-28 against `/opt/homebrew/bin/bash` 5.3.20(1)-release, five runs a
// row, every run identical. zsh 5.9 and ksh93u+ go float and print 0.5, and
// dash has no `**`, so this column is the only one that names a token.
func TestANegativeExponentBlamesWhatFollowsTheOperand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ expr, token string }{
		{"2**-1", "1 "},
		{"1 + 2**-1", "1 "},
		{"2**-1+1", "+1 "},
		{"11 + 2**-1 + 3", "+ 3 "},
		{"1+2**-1*3", "*3 "},
		{"(2**-1)+5", ")+5 "},
		{"2**-(1)", ") "},
		{"2**(0-1)", ") "},
		{"2** - 1", "1 "},
		{"2**-1?3:4", "?3:4 "},
		{"1?2**-1:4", ":4 "},
		{"2**-1, 7", ", 7 "},
		{"2**-1**1", "1 "},
		{"2**-1+2**-1", "+2**-1 "},
		{"2**-x", "x "},
		{"2**-a[0]", "a[0] "},
		{"2**-x++", "++ "},
		{"2**-x++ +1", "+1 "},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			t.Parallel()
			src := `x=1; a=(1); echo $(( ` + tc.expr + ` ))`
			out, _ := answersRun(t, src)
			want := `(error token is "` + tc.token + `")`
			if !strings.Contains(out, "exponent less than 0") || !strings.HasSuffix(strings.TrimRight(out, "\n"), want) {
				t.Errorf("%s: got %q, want it to end %s", tc.expr, out, want)
			}
		})
	}
}
