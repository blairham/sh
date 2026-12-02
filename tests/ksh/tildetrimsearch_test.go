// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// TestATrimLedByASearchingFlavorRemovesASpan: a trim whose pattern opens with
// a `~(…)` group of any flavor but the glob removes the matched span wherever
// it sits, `#` the shortest at the first start, `##` and `%%` the longest
// there, and `%` the longest at the last start; the anchors are the value's
// (#7516). Measured 2026-12-02 on ksh93u+ 2012-08-01, `-c`, every row.
func TestATrimLedByASearchingFlavorRemovesASpan(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{
			"the issue's rows", `v=foobazbarqux; echo ${v##~(E)a+} ${v#~(E)a+} ${v%~(E)a+} ${v%%~(E)a+}`,
			"foobzbarqux foobzbarqux foobazbrqux foobzbarqux\n",
		},
		{"the length at the first start", `v=xaay; echo ${v##~(E)a+} ${v##~(E)a} ${v#~(E)a+}`, "xy xay xay\n"},
		{"the last start, not the last end", `v=abcd; echo ${v%~(E)(bcd|c)} ${v%%~(E)(bcd|c)}`, "abd a\n"},
		{"the longest at the last start", `v=xabbz; echo ${v%~(E)ab*}`, "xz\n"},
		{"an empty match takes nothing", `v=abc; echo ${v%~(E)b*} ${v%%~(E)b*} ${v##~(E)b*} ${v#~(E)b*}`, "abc abc abc abc\n"},
		{"the anchors are the value's", `v=abcabc; echo ${v%~(E)ab$} ${v#~(E)^b}; v=abc; echo ${v%~(E)c$}`, "abcabc abcabc\nab\n"},
		{"an arm without the anchor", `v=xb; echo ${v##~(E)^a|b}; v=xa; echo ${v##~(E)^a|b}`, "x\nxa\n"},
		{
			"the other flavors", `v=abcd; echo ${v%~(G)\(bcd\|c\)} ${v%%~(X)(bcd|c)}; v=xaayaa; echo ${v%~(F)a} ${v##~(L)a}`,
			"abd a\nxaaya xayaa\n",
		},
		{"perl takes the longest too", `v=xaay; echo ${v##~(P)(a|aa)} ${v#~(P)(a|aa)}`, "xy xay\n"},
		{"a fold", `v=XaAy; echo ${v##~(Ei)a+} ${v%~(Ei)a}`, "Xy Xay\n"},
		{"each element of an array", `a=(xaay bab); echo ${a[@]#~(E)a+}`, "xay bb\n"},
		{"a literal's caret is a character", `v=a^b; echo ${v#~(F)^b}`, "a\n"},
		// The controls: the glob stays anchored, and so does a match at the edge.
		{"the glob", `v=xaay; echo ${v##~(K)a} ${v##~(K)a*}`, "xaay xaay\n"},
		{"a group that leaves the glob alone", `v=xaay; echo ${v##~(i)a} ${v#~(i)A} ${v%~(i)a}`, "xaay xaay xaay\n"},
		{"an edge", `v=foobazbarqux; echo ${v##~(E)^a+} ${v##~(E)f}`, "foobazbarqux oobazbarqux\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, st := runKsh(t, t.TempDir(), c.src); out != c.want || st != 0 {
				t.Errorf("got %q status %d, want %q at 0", out, st, c.want)
			}
		})
	}
}
