// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A closure in front of an alternation is decided before the arms are: the
// longest `*` that leaves an arm a match wins, whichever arm that is (#7278).
// Measured 2026-12-25 against zsh 5.9.3 (`zsh -f`), every value.
//
// The second line is the pair that holds the arms fixed and moves the order
// they are written in: both are empty, so the arm order is not what decides.
// The last line is the control: no closure stands in front of the group, and
// the first arm that leaves the rest a match still wins.
func TestAClosureBeforeAnAlternationIsDecidedFirst(t *testing.T) {
	t.Parallel()
	out, st := runZsh(t, t.TempDir(), `q=foobazbarqux v=abcbcab w=abcbc x=axcxd
print -r -- "[${q##(foo|bar)*(baz|qux)}][${q##*(baz|ba)}][${v##*(bc|b)}][${x##(a|b)*(c|d)}]"
print -r -- "[${q##foo*(baz|qux)}][${q##foo*(qux|baz)}][${q#foo*(baz|qux)}]"
print -r -- "[${(SM)q##(foo|bar)*(baz|qux)}][${(SMI:2:)q%%(foo|bar)*(baz|qux)}]"
print -r -- "[${q/foo*(baz|qux)/X}][${q//*(baz|qux)/X}][${(S)q##*(baz|qux)}]"
setopt extendedglob
print -r -- "[${q##foo?#(baz|qux)}][${q##f[a-z]#(baz|qux)}][${q##(f|fo)o#(baz|b)}]"
print -r -- "[${w##*(b|bc)}][${v##(a|ab)}][${v##(a|ab)c}]"`)
	want := "[][rqux][][]\n[][][barqux]\n[foobazbarqux][foobazbarqux]\n" +
		"[X][X][]\n[][][barqux]\n[c][bcbcab][bcab]\n"
	if out != want || st != 0 {
		t.Errorf("closure before an alternation = %q (status %d), want %q", out, st, want)
	}
}

// A repeating group takes its arms in written order and goes round again
// before it stops, under `kshglob` and as a closure over a group alike
// (#7519). Measured 2026-12-25 against zsh 5.9.3, every value.
//
// `+(a|bc)` is the row that says another repetition is tried before
// stopping — a, bc, bc, a — and `+(a|abc)` on `abcabc` the one that says the
// first arm is kept when no second round follows it, though the second arm
// would have reached further.
func TestARepeatingGroupTakesTheWrittenArm(t *testing.T) {
	t.Parallel()
	out, st := runZsh(t, t.TempDir(), `setopt kshglob
a=abcbcab b=abcabc
print -r -- "[${a##+(a|ab)}][${a##?(a|ab)}][${a##*(a|ab)}][${a##!(a|ab)}]"
print -r -- "[${b##+(a|ab)}][${b##?(a|ab)}][${b##*(a|ab)}][${b##+(a|abc)}]"
print -r -- "[${a##+(a|bc)}][${a##+(ab|a)}][${a##+(a|ab)c}][${a/+(a|ab)/X}][${(S)a%%+(a|ab)}]"
unsetopt kshglob; setopt extendedglob
print -r -- "[${a##(a|ab)#}][${a##(a|ab)##}][${a##(a|bc)#}]"`)
	want := "[bcbcab][bcbcab][bcbcab][]\n[bcabc][bcabc][bcabc][bcabc]\n" +
		"[b][cbcab][bcab][Xbcbcab][abcbcb]\n[bcbcab][bcbcab][b]\n"
	if out != want || st != 0 {
		t.Errorf("repeating group = %q (status %d), want %q", out, st, want)
	}
}
