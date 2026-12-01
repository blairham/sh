// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import (
	"strings"
	"testing"
)

// Under `set -x`, `=`, `:=`, `?` and `:?` on a table's empty key warn `adding
// empty subscript` in ksh93 when the key is already there, as when it is
// made — and a `:=` that stores warns once, for its store. Measured
// 2026-12-01 on ksh93u+ 2012-08-01, `-c` (#7211).
func TestAnOperatorOnAPresentEmptyKeyWarnsUnderTrace(t *testing.T) {
	t.Parallel()
	const warn = "adding empty subscript"
	for _, tc := range []struct {
		src  string
		want int
	}{
		{`typeset -A a; a[""]=v; set -x; : ${a[""]?x}`, 1},
		{`typeset -A a; a[""]=v; set -x; : ${a[""]=x}`, 1},
		{`typeset -A a; a[""]=v; set -x; : ${a[""]:=x}`, 1},
		{`typeset -A a; a[""]=v; set -x; : ${a[""]:?x}`, 1},
		{`typeset -A a; set -x; : ${a[""]=x} ${a[""]=y}`, 2},
		// Controls: the storing `:=` warns once, and the reads that are not
		// a place warn not at all.
		{`typeset -A a; a[""]=; set -x; : ${a[""]:=x}`, 1},
		{`typeset -A a; a[""]=v; set -x; : ${a[""]} ${a[""]-x} ${a[""]+x} ${a[""]:-x}`, 0},
	} {
		out, _ := runKshWithPrelude(t, tc.src)
		if got := strings.Count(out, warn); got != tc.want {
			t.Errorf("%s\n warned %d times, want %d: %q", tc.src, got, tc.want, out)
		}
	}
}
