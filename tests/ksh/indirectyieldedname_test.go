// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestAnOperatorActsOnTheNameAReferenceYields: `${!x OP}` on a reference
// aimed at a name applies the operator to that name as the value (#7989).
// Measured 2026-12-28 on ksh93u+ 2012-08-01, `-c`, every row five times.
func TestAnOperatorActsOnTheNameAReferenceYields(t *testing.T) {
	const x = `y=v; typeset -n x=y; `
	for _, c := range []struct{ src, want string }{
		{x + `echo "[${!x#y}]"`, "[]\n"},
		{x + `echo "[${!x/y/Q}]"`, "[Q]\n"},
		{x + `echo "[${!x:0:1}]"`, "[y]\n"},
		{x + `echo "[${!x-d}]"`, "[y]\n"},
		// The control: the bare spelling was already the name.
		{x + `echo "[${!x}]"`, "[y]\n"},
	} {
		out, _ := runKsh(t, t.TempDir(), c.src)
		if out != c.want {
			t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
		}
	}
}
