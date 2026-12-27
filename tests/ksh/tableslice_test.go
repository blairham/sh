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

// TestASliceOfASparseArrayCountsSubscripts: over an indexed array with gaps,
// the offset names a subscript and a negative one counts back from one past
// the highest subscript; the length counts elements (#7842). Measured
// 2026-12-27 on ksh93u+ 2012-08-01, `-c`, every row five times.
func TestASliceOfASparseArrayCountsSubscripts(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`a=(p q r); unset 'a[1]'; echo "<${a[@]: -2}><${a[@]:2}>"`, "<r><r>\n"},
		{`a=(p q r s); unset 'a[0]'; echo "<${a[@]:1}><${a[@]: -4}><${a[@]:0:1}>"`, "<q r s><q r s><q>\n"},
		{`a=(p q r); a[5]=s; echo "<${a[@]: -2}><${a[@]:4}><${a[@]:3:2}><${a[@]: -6}>"`, "<s><s><s><p q r s>\n"},
		{`a=(p q r); a[5]=s; a[9]=t; echo "<${a[@]:1:3}><${a[@]: -6:2}><${a[@]: -8:2}>"`, "<q r s><s t><r s>\n"},
		{`typeset -a a; a[3]=x; a[7]=y; echo "<${a[@]:4}><${a[@]: -5}><${a[@]:1:1}>"`, "<y><x y><x>\n"},
		{`a=(p q r); a[5]=s; typeset -n n=a; echo "<${n[@]:4}>"`, "<s>\n"},
		// The controls: a dense array, and a gap the slice never reaches.
		{`a=(p q r); echo "<${a[@]:2}><${a[@]: -2}>"`, "<r><q r>\n"},
		{`a=(p q r); unset 'a[2]'; echo "<${a[@]: -1}><${a[@]: -2}>"`, "<q><p q>\n"},
	} {
		out, _ := runKsh(t, t.TempDir(), c.src)
		if out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
