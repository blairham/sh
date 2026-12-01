// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// `read -A` into an element reached through a reference stores what the
// direct spelling stores: the indexed array is refilled from its first
// element, and a table's key nests the words. Both shapes of reference count —
// an element of a reference to the array, and a reference to the element.
//
// Measured on ksh93u+ 2012-08-01, `-c` (#6993).
func TestReadArrayIntoAnElementThroughAReference(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"b=(x y z); typeset -n r=b; read -A 'r[1]' <<< p; typeset -p b", "typeset -a b=([0]=p [2]=z)\n"},
		{"b=(x y z); typeset -n r='b[1]'; read -A r <<< p; typeset -p b r", "typeset -a b=([0]=p [2]=z)\ntypeset -n r='b[1]'\n"},
		{"typeset -A m; typeset -n r=m; read -A 'r[k]' <<< 'p q'; typeset -p m", "typeset -A m=([k]=(p q) )\n"},
		{"typeset -A m; typeset -n r='m[k]'; read -A r <<< 'p q'; typeset -p m", "typeset -A m=([k]=(p q) )\n"},
		// A reference to the whole array is a whole-array store, as before.
		{"b=(x y z); typeset -n r=b; read -A r <<< 'p q'; typeset -p b", "typeset -a b=(p q)\n"},
	} {
		out, _ := runKshWithPrelude(t, c.src)
		if out != c.want {
			t.Errorf("%s = %q, want %q", c.src, out, c.want)
		}
	}
}
