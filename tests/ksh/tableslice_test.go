// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestANegativeTableSliceOffsetIsItsMagnitude: a negative offset in a slice
// of a whole table starts at position n of the table's words, as `+n` would,
// rather than n back from the end — and a literal with subscripts is a table
// here, sparse or not. An indexed array counts back from the end (#7839).
// Measured 2026-12-27 on ksh93u+ 2012-08-01, `-c`, every row five times.
func TestANegativeTableSliceOffsetIsItsMagnitude(t *testing.T) {
	const m = `typeset -A m=([x]=p [y]=q [z]=r); `
	for _, c := range []struct{ src, want string }{
		{m + `echo "<${m[@]: -1}>"`, "<q r>\n"},
		{m + `echo "<${m[@]: -2}>"`, "<r>\n"},
		{m + `echo "<${m[@]: -3}>"`, "<>\n"},
		{m + `echo "<${m[*]: -1:1}>"`, "<q>\n"},
		{m + `typeset -n n=m; echo "<${n[@]: -1}>"`, "<q r>\n"},
		{`a=([0]=p [5]=q [6]=r); echo "<${a[@]: -2}>"`, "<r>\n"},
		// The controls: an indexed array counts back from the end, and a
		// positive offset over a table was already right.
		{`b=(p q r); echo "<${b[@]: -1}>"`, "<r>\n"},
		{`b=(p q r); b[5]=s; echo "<${b[@]: -1}>"`, "<s>\n"},
		{m + `echo "<${m[@]:1}>"`, "<q r>\n"},
	} {
		out, _ := runKsh(t, t.TempDir(), c.src)
		if out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
