// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ash_test

import "testing"

// TestAnOffsetBeforeTheStartIsEmptyAfterTheLength: a negative substring
// offset that reaches back past the first character answers nothing, but the
// length is read first, so an assignment in it lands. An offset that reaches
// exactly the start is the whole (#7850). Measured 2026-12-27 on BusyBox
// 1.37.0 in the pinned alpine image, `-c`, every row five times.
func TestAnOffsetBeforeTheStartIsEmptyAfterTheLength(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{`v=abc; echo "<${v: -5}><${v: -4}><${v: -5:2}>"`, "<><><>\n"},
		{`v=abc; echo "<${v: -5:$((n=4))}><$n>"`, "<><4>\n"},
		// The controls: an offset at the start, or after it.
		{`v=abc; echo "<${v: -3}><${v: -2:1}>"`, "<abc><b>\n"},
	} {
		if out, st := run(t, c.src); out != c.want || st != 0 {
			t.Errorf("%s\n got %q status %d\nwant %q at 0", c.src, out, st, c.want)
		}
	}
}
