// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// Inside double quotes, a range that slices an array and then names modifiers
// takes the elements and drops the modifiers: the quotes join what the slice
// leaves, unchanged. Whether the quoted list is joined decides — where the
// fields survive the quotes, and unquoted, the modifiers apply to each
// element.
//
// Measured 2026-12-27 on zsh 5.9.3, `-f -c` with `X` as `$0` after `set -- p
// q r`, five runs a row, identical every run (#7889).
func TestAQuotedJoinedSliceDropsItsModifiers(t *testing.T) {
	const set = `set -- p q r; a=(p q r); b=(/a/x.c /b/y.c /c/z.c); `
	for _, c := range []struct{ name, src, want string }{
		{"a case modifier", set + `printf '<%s>' "${a:1:u}"`, "<q r>"},
		{"with a length", set + `printf '<%s>' "${a:1:1:u}"`, "<q>"},
		{"an offset of nothing", set + `printf '<%s>' "${a:0:u}"`, "<p q r>"},
		{"a negative offset", set + `printf '<%s>' "${a: -1:u}"`, "<r>"},
		{"a tail", set + `printf '<%s>' "${b:1:t}"`, "</b/y.c /c/z.c>"},
		{"a head", set + `printf '<%s>' "${b:1:h}"`, "</b/y.c /c/z.c>"},
		{"a substitution", `a=(pxx qxx rxx); printf '<%s>' "${a:1:s/x/y/}"`, "<qxx rxx>"},
		{"two modifiers", set + `printf '<%s>' "${a:1:t:u}"`, "<q r>"},
		{"star subscript", set + `printf '<%s>' "${a[*]:1:u}"`, "<q r>"},
		{"the joined positionals", set + `printf '<%s>' "${*:2:u}"`, "<q r>"},
		{"inside a word", set + `printf '<%s>' "x${a:1:u}y"`, "<xq ry>"},
		{"assigned", set + `x="${a:1:u}"; printf '<%s>' "$x"`, "<q r>"},
		{"a case flag", set + `printf '<%s>' "${(U)b:1:t}"`, "</B/Y.C /C/Z.C>"},
		{"a case flag, a length", set + `printf '<%s>' "${(L)a:1:1:u}"`, "<q>"},
		{"a join flag", set + `printf '<%s>' "${(j:,:)a:1:u}"`, "<q,r>"},
		{"then split", set + `printf '<%s>' "${(s: :)a:1:u}"`, "<q><r>"},
		{
			"an unknown modifier is still refused",
			set + `printf '<%s>' "${a:1:i}" 2>&1; echo " st=$?"`,
			"zsh:1: unrecognized modifier `i'\n",
		},
		// Controls: the fields kept, unquoted, no slice, and a scalar all
		// apply the modifiers.
		{"fields kept", set + `printf '<%s>' "${(@)a:1:u}"`, "<Q><R>"},
		{"at subscript", set + `printf '<%s>' "${a[@]:1:u}"`, "<Q><R>"},
		{"unquoted", set + `printf '<%s>' ${a:1:u}`, "<Q><R>"},
		{"unquoted star subscript", set + `printf '<%s>' ${a[*]:1:u}`, "<Q><R>"},
		{"no slice", set + `printf '<%s>' "${a:u}"`, "<P Q R>"},
		{"a scalar", `s=abcdef; printf '<%s>' "${s:1:u}"`, "<BCDEF>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
