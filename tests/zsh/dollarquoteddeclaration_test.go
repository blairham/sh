// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A declaration's `name=$'...'` operand stores the decoded text, and `$_`
// after the line is `local`, as real zsh has both (#6423). The decoding is
// the half the plain declaration route does for itself: storing the escape as
// written leaves `\t` in d1 and fails here.
//
// Measured 2026-12-27 against zsh 5.9.3 (aarch64-apple-darwin27.2.0), `zsh
// -f -c` on the script below.
func TestADollarQuotedDeclarationValueIsDecoded(t *testing.T) {
	const src = `dq() { local d1=$'\t ' d2=$'a\nb' d3=$'x y' d4
print -r -- "<$d1>" "$d2" "$d3" "$_" ${+d4}; typeset -p d1 d2 d3
integer i=$'3'; print $i; }; dq`
	const want = "<\t > a\nb x y local 1\n" +
		"typeset d1=$'\\t '\ntypeset d2=$'a\\nb'\ntypeset d3='x y'\n3\n"
	out, status, errs := runZshUTF8(t, src)
	if out != want || status != 0 || errs != "" {
		t.Errorf("got %q at %d (stderr %q), want %q at 0", out, status, errs, want)
	}
}
