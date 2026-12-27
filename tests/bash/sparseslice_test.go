// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestASliceOfASparseArrayCountsSubscripts: the offset of `${a[@]:off:len}`
// over an indexed array with gaps names a subscript, so the slice starts at
// the first element whose subscript is at least the offset, and a negative
// offset counts back from one past the highest subscript. The length counts
// elements (#7842). Measured 2026-12-27 on bash 5.3.20 and bash 3.2.57, `-c`,
// every row five times.
func TestASliceOfASparseArrayCountsSubscripts(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ src, want string }{
		{`a=(p q r); unset 'a[1]'; echo "<${a[@]: -2}><${a[@]:2}>"`, "<r><r>\n"},
		{`a=(p q r s); unset 'a[0]'; echo "<${a[@]:1}><${a[@]: -4}><${a[@]:0:1}>"`, "<q r s><q r s><q>\n"},
		{`a=(p q r); a[5]=s; echo "<${a[@]: -2}><${a[@]:4}><${a[@]:3:2}>"`, "<s><s><s>\n"},
		{`a=(p q r); a[5]=s; a[9]=t; echo "<${a[@]:1:3}><${a[@]: -6:2}><${a[@]: -8:2}>"`, "<q r s><s t><r s>\n"},
		{`a=([3]=x [7]=y); echo "<${a[@]:4}><${a[@]: -5}><${a[@]:1:1}><${a[@]:3:4}>"`, "<y><x y><x><x y>\n"},
		{`a=(p q r); unset 'a[1]'; x="${a[*]:2}"; echo "<$x>"`, "<r>\n"},
		// The controls: a dense array, and a gap after the last element
		// the slice reaches.
		{`a=(p q r); echo "<${a[@]:2}><${a[@]: -2}>"`, "<r><q r>\n"},
		{`a=(p q r); unset 'a[2]'; echo "<${a[@]: -1}><${a[@]: -2}>"`, "<q><p q>\n"},
	} {
		out, _ := runBash(t, dir, c.src)
		if out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
