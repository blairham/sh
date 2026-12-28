// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A `function` body's reference aimed at its own name reads the shell's own
// name, and so does everything that goes through it: a plain `unset` removes
// that name and leaves the reference aimed, an element's `unset` removes that
// array's element, and `${!x}` answers the name the reference points at,
// which is its own. Measured 2026-12-27 against ksh93u+ 2012-08-01
// (`/bin/ksh`) from script files, five runs a row, every run identical. This
// shell left the shell's own name as it was and said `no reference name` for
// the expansion (#7961).
//
// The minimal pair is the first two rows: `unset x` and `unset -n x` over the
// same reference, one reaching the shell's own name and the other taking the
// reference. The write after the `unset` is what says the reference stands.
// See interp.Semantics.UnsetThroughASelfReferenceReachesTheShellsOwnName.
func TestASelfReferenceInAFunctionReachesTheShellsOwnName(t *testing.T) {
	t.Parallel()
	const frozen = "p.sh[1]: f[1]: unset: warning: x: is read only\n"
	for _, c := range []struct{ name, src, want string }{
		{"the row: unset", `x=5; function f { typeset -n x=x; unset x; echo "in=${x-unset}"; }; f; echo "out=${x-unset}"`, "in=unset\nout=unset\n"},
		{"the pair: unset -n", `x=5; function f { typeset -n x=x; unset -n x; echo "in=${x-unset}"; }; f; echo "out=${x-unset}"`, "in=unset\nout=5\n"},
		{"the reference stands", `x=5; function f { typeset -n x=x; unset x; x=9; typeset -p x; }; f; echo "out=${x-unset}"`, "typeset -n x=x\nout=9\n"},
		{"no global", `function f { typeset -n x=x; unset x; echo "st=$? in=${x-unset}"; }; f; echo "out=${x-unset}"`, "st=0 in=unset\nout=unset\n"},
		{"a second unset", `x=5; function f { typeset -n x=x; unset x; unset x; echo "st=$?"; }; f; echo "out=${x-unset}"`, "st=0\nout=unset\n"},
		{"a frozen name", `x=5; readonly x; function f { typeset -n x=x; unset x; echo "st=$?"; }; f; echo "out=${x-unset}"`, frozen + "st=1\nout=5\n"},
		{"an element", `x=(a b c); function f { typeset -n x=x; unset "x[1]"; echo "${#x[@]}"; }; f; echo "${x[@]}"`, "2\na c\n"},
		{"an element of a frozen array", `x=(a b); readonly x; function f { typeset -n x=x; unset "x[0]"; echo "st=$?"; }; f; echo "${x[@]}"`, frozen + "st=1\na b\n"},
		{"the expansion", `x=5; function f { typeset -n x=x; echo "<${!x}>"; }; f`, "<x>\n"},
		{"the expansion, no global", `function f { typeset -n x=x; echo "<${!x}>"; }; f`, "<x>\n"},
		{"the expansion's operators", `x=5; function f { typeset -n x=x; echo "${!x-D}" "${!x+A}"; }; f`, "x A\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
