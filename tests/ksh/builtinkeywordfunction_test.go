// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package ksh_test

import "testing"

// Inside a `function`-form body, `builtin` puts the shell's own location in
// front of its complaint and no function frame; at the top level and in a
// `name()` body it writes the complaint bare.
//
// Measured 2026-12-01 on ksh93u+ 2012-08-01 under `-c` (#7013).
func TestBuiltinInAKeywordFunctionIsLocatedAtTheShell(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"function f { builtin foo; echo st=$?; }; f", "ksh: builtin: foo: not found\nst=1\n"},
		{"function f { builtin typeset; echo st=$?; }; f", "ksh: builtin: typeset: restricted name\nst=1\n"},
		{"function f { g; }; g() { builtin foo; }; f", "ksh: builtin: foo: not found\n"},
		{"true\nfunction f { builtin foo; }; f", "ksh[2]: builtin: foo: not found\n"},
		{"function f {\n\nbuiltin foo; }\nf", "ksh[4]: builtin: foo: not found\n"},
		{"builtin foo", "builtin: foo: not found\n"},
		{"f() { builtin foo; }; f", "builtin: foo: not found\n"},
	} {
		out, _ := runKshWithPrelude(t, c.src)
		if out != c.want {
			t.Errorf("%s = %q, want %q", c.src, out, c.want)
		}
	}
}
