// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestAnOffsetBeforeTheStartIsEmpty: a negative substring or slice offset
// that reaches back past the first character or element answers nothing, and
// the length is never read. An offset that reaches exactly the start is the
// whole (#7850). Measured 2026-12-27 on bash 5.3.20 and bash 3.2.57, `-c`,
// every row five times.
func TestAnOffsetBeforeTheStartIsEmpty(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ src, want string }{
		{`v=abc; echo "<${v: -5}><${v: -4}><${v: -5:2}><${v: -4:9}>"`, "<><><><>\n"},
		{`b=(p q r); echo "<${b[@]: -5}><${b[@]: -4:1}><${b[*]: -4}>"`, "<><><>\n"},
		{`b=(p q r); echo "<${b[1]: -5}><${b: -5}>"`, "<><>\n"},
		{`set -- p q r; echo "<${@: -5}><${*: -5}>"`, "<><>\n"},
		{`b=([0]=p [5]=q); echo "<${b[@]: -7}>"`, "<>\n"},
		// The length is not read: no assignment, and no refusal.
		{`v=abc; echo "<${v: -5:$((n=4))}><$n>"`, "<><>\n"},
		{`v=abc; b=(p q r); echo "<${v: -5:-9}><${b[@]: -5:-9}>"; echo st=$?`, "<><>\nst=0\n"},
		// The controls: an offset at the start, or after it.
		{`v=abc; echo "<${v: -3}><${v: -2}><${v: -3:1}>"`, "<abc><bc><a>\n"},
		{`b=(p q r); echo "<${b[@]: -3}><${b[@]: -1}>"`, "<p q r><r>\n"},
		{`b=([0]=p [5]=q); echo "<${b[@]: -6}>"`, "<p q>\n"},
	} {
		out, _ := runBash(t, dir, c.src)
		if out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
