// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A reference aimed at a `function` body's reference to its own name is a
// reference to the shell's own name, which is where the self reference
// refers: the declaration is taken, and reads, writes and `unset` through it
// all reach the shell's own name. Measured 2026-12-27 against ksh93u+
// 2012-08-01 (`/bin/ksh`) from script files, five runs a row, every run
// identical. This shell refused the declaration as `invalid self reference`
// and, once that was fixed, left the shell's own name as it was for every
// write (#7979).
//
// The minimal pair is the first two rows: the same chain, read and then
// written. The read already reached the shell's own name, so it is the write
// that the change is about. See
// interp.Semantics.WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName.
func TestAReferenceToASelfReferenceReachesTheShellsOwnName(t *testing.T) {
	t.Parallel()
	const pre = "x=5; function f { typeset -n x=x; typeset -n z=x; "
	const arr = "x=(a b); function f { typeset -n x=x; typeset -n z=x; "
	for _, c := range []struct{ name, src, want string }{
		{"the pair: a read", pre + `echo "${!z} $z"; }; f; echo "out=$x"`, "x 5\nout=5\n"},
		{"the row: a write", pre + `z=3; }; f; echo "out=$x"`, "out=3\n"},
		{"the declaration is listed", pre + `typeset -p z; }; f`, "typeset -n z=x\n"},
		{"an append", pre + `z+=1; }; f; echo "out=$x"`, "out=51\n"},
		{"read", pre + `read z <<< r; }; f; echo "out=$x"`, "out=r\n"},
		{"no global", `function f { typeset -n x=x; typeset -n z=x; echo "<${!z}> <$z>"; z=1; }; f; echo "out=${x-unset}"`, "<x> <>\nout=1\n"},
		{"a longer chain", pre + `typeset -n w=z; w=4; }; f; echo "out=$x"`, "out=4\n"},
		{"a frozen name", "x=5; readonly x; function f { typeset -n x=x; typeset -n z=x; " + `z=3; echo "st=$?"; }; f; echo "out=$x"`, "p.sh[1]: f: line 1: x: is read only\nout=5\n"},
		{"unset", pre + `unset z; echo "in=${x-unset}"; }; f; echo "out=${x-unset}"`, "in=unset\nout=unset\n"},
		{"unset -n takes the reference", pre + `unset -n z; echo "$x"; }; f; echo "out=$x"`, "5\nout=5\n"},
		{"an element", arr + `echo "${z[1]} ${#z[@]}"; z[2]=c; }; f; echo "${x[@]}"`, "b 2\na b c\n"},
		{"an element's append", arr + `z[1]+=Z; }; f; echo "${x[@]}"`, "a bZ\n"},
		{"a list append", arr + `z+=(c); }; f; echo "${x[@]}"`, "a b c\n"},
		{"a list", arr + `z=(p q); }; f; echo "${x[@]}"`, "p q\n"},
		{"an element's unset", "x=(a b c); function f { typeset -n x=x; typeset -n z=x; " + `unset "z[1]"; }; f; echo "${x[@]}"`, "a c\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, _ := runKshFile(t, c.src+"\n"); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}
