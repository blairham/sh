// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A quoted range slice of an array slices the elements and then joins them,
// flagged or not. The operator decides: a flag changes the elements and the
// separator, never whether the offset counts elements or characters.
//
// Measured 2026-12-27 on zsh 5.9.3, `-f -c` with `X` as `$0` after `set -- p
// q r`, five runs a row, identical every run (#7875). `"${a:1}"` is `q r` in
// the same shell, the unflagged control, and `"${(U)b:t}"` keeps the join
// ahead of a modifier range.
func TestAQuotedFlaggedSliceSlicesTheElements(t *testing.T) {
	const set = `set -- p q r; a=(p q r); `
	for _, c := range []struct{ name, src, want string }{
		{"a join flag", set + `printf '<%s>' "${(j:,:)a:1}"`, "<q,r>"},
		{"a case flag", set + `printf '<%s>' "${(U)a:1}"`, "<Q R>"},
		{"with a length", set + `printf '<%s>' "${(U)a:1:1}"`, "<Q>"},
		{"with a negative length", set + `printf '<%s>' "${(U)a:1:-1}"`, "<Q>"},
		{"a negative offset", `a=(pp qq rr); printf '<%s>' "${(U)a: -2}"`, "<QQ RR>"},
		{"star subscript", set + `printf '<%s>' "${(U)a[*]:1}"`, "<Q R>"},
		{"the positionals", set + `printf '<%s>' "${(U)*:1}"`, "<P Q R>"},
		{"an ordering flag", `a=(r q p); printf '<%s>' "${(o)a:1}"`, "<q p>"},
		{"then split", set + `printf '<%s>' "${(s: :)a:1}"`, "<q><r>"},
		{"an empty element", `a=(p '' r); printf '<%s>' "${(U)a:1}"`, "< R>"},
		{"past the end", set + `printf '<%s>' "${(U)a:5}"`, "<>"},
		{"nested and counted", set + `printf '<%s>' "${#${(U)a:1}}"`, "<3>"},
		{"assigned", set + `x="${(U)a:1}"; printf '<%s>' "$x"`, "<Q R>"},
		{
			"an end behind the start",
			set + `printf '<%s>' "${(U)a:1:-5}" 2>&1`,
			"zsh:1: substring expression: -2 < 1\n",
		},
		{
			"an end behind the start, at the end",
			set + `printf '<%s>' "${(U)a:3:-1}" 2>&1`,
			"zsh:1: substring expression: 2 < 3\n",
		},
		// Controls: unflagged, the joined spelling already sliced the
		// elements; `@` keeps the fields; a modifier range is the joined
		// word's.
		{"unflagged", set + `printf '<%s>' "${a:1}"`, "<q r>"},
		{"fields kept", set + `printf '<%s>' "${(@U)a:1}"`, "<Q><R>"},
		{"a modifier range", `b=(/a/x.c /b/y.c); printf '<%s>' "${(U)b:t}"`, "<Y.C>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
