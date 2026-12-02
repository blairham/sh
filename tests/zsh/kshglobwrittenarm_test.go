// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// Under `kshglob` an `@(…)` group takes its arm in written order in a longest
// trim and a substitution, as the bare group does (#7280). Measured
// 2026-12-01 against zsh 5.9.2, every line; the last line is the bare group
// the first two are spelled after, which already agreed.
func TestAKshglobAtGroupTakesTheWrittenArm(t *testing.T) {
	t.Parallel()
	out, st := runZsh(t, t.TempDir(), `setopt kshglob
a=abcbcab b=abcabc
print -r -- "[${a##@(a|ab)}][${b##*@(b|bc)}][${a##@(ab|a)}]"
print -r -- "[${a//@(a|ab)/X}][${a/@(a|ab)/X}][${b##@(a|ab)@(c|cb)}]"
print -r -- "[${(S)b%%@(b|bc)}][${(SM)b##*@(b|bc)}][${a##@(a|@(ab|a))}]"
print -r -- "[${a##(a|ab)}]"`)
	want := "[bcbcab][c][cbcab]\n[XbcbcXb][Xbcbcab][abc]\n[abcac][abcab][bcbcab]\n[bcbcab]\n"
	if out != want || st != 0 {
		t.Errorf("@(…) under kshglob = %q (status %d), want %q", out, st, want)
	}
}
