// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp_test

import "testing"

// A subscript is evaluated once per expansion whatever its text needs to be
// read: the operator's test and the expansion share one read, so `i` moves
// once. The rows hold the arithmetic fixed and vary only whether the text
// between the brackets is one plain literal, which is what decided it —
// blanks, a `$`, and a quote each sent the text through an expansion that let
// go of the read hold, and `i++` ran a second time (#7649).
func TestASubscriptsTextKeepsTheReadHold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{"one plain literal, the control", `echo ${x[i++]:-d} $i`, "a 1\n"},
		{"blanks around it", `echo ${x[ i++ ]:-d} $i`, "a 1\n"},
		{"a blank before it", `echo ${x[ i++]:-d} $i`, "a 1\n"},
		{"a blank inside it", `echo ${x[i ++]:-d} $i`, "a 1\n"},
		{"the colon-less operator", `echo ${x[ i++ ]-d} $i`, "a 1\n"},
		{"the alternative operator", `echo ${x[ i++ ]:+d} $i`, "d 1\n"},
		{"quoted", `echo ${x["i"++]:-d} $i`, "a 1\n"},
		{"a parameter in it", `j=0; echo ${x[$j+i++]:-d} $i`, "a 1\n"},
		{"an element in it", `y=(0); echo ${x[${y[0]}+i++]:-d} $i`, "a 1\n"},
		{"inside quotes", `echo "${x[ i++ ]:-d}" $i`, "a 1\n"},
		{"once per pass of a loop", `for k in 1 2; do echo ${x[ i++ ]:-d}; done; echo $i`, "a\nb\n2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, _ := runGrammar(t, `x=(a b c); i=0; `+tc.src, nil, nil)
			if out != tc.want {
				t.Errorf("%s: got %q, want %q", tc.src, out, tc.want)
			}
		})
	}
}
