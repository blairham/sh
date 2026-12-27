// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package zsh_test

import "testing"

// A quoted "$@" keeps one field per parameter, so a modifier range applies to
// each parameter rather than to the list joined into one word. Whether the
// fields survive the quotes decides: "$*" is one word and the modifiers see
// it whole.
//
// Measured 2026-12-27 on zsh 5.9.3, `-f -c` with `X` as `$0` after `set -- p
// q r`, five runs a row, identical every run (#7894).
func TestAQuotedAtAppliesModifiersPerParameter(t *testing.T) {
	const set = `set -- p q r; `
	const paths = `set -- /a/x.c /b/y.c; `
	for _, c := range []struct{ name, src, want string }{
		{"a case modifier", set + `printf '<%s>' "${@:u}"`, "<P><Q><R>"},
		{"a tail", paths + `printf '<%s>' "${@:t}"`, "<x.c><y.c>"},
		{"after a slice from $0", set + `printf '<%s>' "${@:1:u}"`, "<P><Q><R>"},
		{"after a slice", set + `printf '<%s>' "${@:2:u}"`, "<Q><R>"},
		{"with a length", set + `printf '<%s>' "${@:2:1:u}"`, "<Q>"},
		{"a tail after a slice", paths + `printf '<%s>' "${@:1:t}"`, "<x.c><y.c>"},
		{"inside a word", set + `printf '<%s>' "x${@:2:u}y"`, "<xQ><Ry>"},
		// Controls: the joined spelling, the flagged route and a written
		// `[@]` were already right.
		{"star joins", set + `printf '<%s>' "${*:u}"`, "<P Q R>"},
		{"star takes one tail", paths + `printf '<%s>' "${*:t}"`, "<y.c>"},
		{"star drops after a slice", set + `printf '<%s>' "${*:2:u}"`, "<q r>"},
		{"flagged", paths + `printf '<%s>' "${(U)@:t}"`, "<X.C><Y.C>"},
		{"argv at subscript", set + `printf '<%s>' "${argv[@]:1:u}"`, "<P><Q><R>"},
		{"unquoted", set + `printf '<%s>' ${@:u}`, "<P><Q><R>"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _ := runZsh(t, t.TempDir(), c.src)
			if out != c.want {
				t.Errorf("%s\n got %q\nwant %q", c.src, out, c.want)
			}
		})
	}
}
