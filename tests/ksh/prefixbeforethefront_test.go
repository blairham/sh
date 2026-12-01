// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// A prefix's subscript that counts back past the first element is refused
// where the entry is read: ahead of its trace line, and in front of a program
// as in front of a special builtin — the program does not run and the status
// is 1.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01 under `-c` (#6990).
func TestAPrefixSubscriptBeforeTheFrontIsRefusedInTurn(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"b=(x y z)\nset -x; b[-9]=Q :\necho end", "ksh: line 2: b: subscript out of range\n"},
		{"b=(x y z)\nb[-9]=Q /bin/echo ran; echo st=$?", "ksh: line 2: b: subscript out of range\nst=1\n"},
		{"s=str\ns[-1]=Q /bin/echo ran; echo st=$?", "ksh: line 2: s: subscript out of range\nst=1\n"},
		{"unset n\nn[-1]=Q /bin/echo ran; echo st=$?", "ksh: line 2: n: subscript out of range\nst=1\n"},
		// And one that lands inside the array places, as it did.
		{"b=(x y z)\nb[-1]=Q /bin/echo ran; echo st=$?", "ran\nst=0\n"},
	} {
		out, _ := runKshWithPrelude(t, c.src)
		if out != c.want {
			t.Errorf("%q = %q, want %q", c.src, out, c.want)
		}
	}
}
