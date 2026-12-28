// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestEveryReadonlyOperandPathFreezes walks the paths an operand of
// `readonly` takes through the builtin's own loop — a plain value, an append
// to a scalar and to an array, a kind letter with a literal, with a quoted
// literal and with no value, a valueless name, a frozen name, a function and a
// local — and reads back what each left with `declare -p`.
//
// It exists for #7907: a mutant that dropped the freeze from the append path
// survived every narrow test, because nothing read the attribute back after a
// `readonly a+=…`. Each row here is one branch of that loop, so a refactor that
// loses a freeze, a value or a kind on any of them fails a row of its own.
//
// Measured 2026-12-27 on bash 5.3.20 (`/opt/homebrew/bin/bash`), a script
// file, one line per row.
func TestEveryReadonlyOperandPathFreezes(t *testing.T) {
	for _, c := range []struct{ name, src, out, errs string }{
		{"a value", "readonly b=5; declare -p b\n", "declare -r b=\"5\"\n", ""},
		{"an append to a scalar", "a=1; readonly a+=2; declare -p a\n", "declare -r a=\"12\"\n", ""},
		{
			"an append to an array", "h=(1 2); readonly h+=(3); declare -p h\n",
			"declare -ar h=([0]=\"1\" [1]=\"2\" [2]=\"3\")\n", "",
		},
		{"an array letter and a literal", "readonly -a c=(1 2); declare -p c\n", "declare -ar c=([0]=\"1\" [1]=\"2\")\n", ""},
		{"an assoc letter and a literal", "readonly -A m=([k]=v); declare -p m\n", "declare -Ar m=([k]=\"v\" )\n", ""},
		{"a quoted literal", "readonly -a q=\"(1 2)\"; declare -p q\n", "declare -ar q=([0]=\"1\" [1]=\"2\")\n", ""},
		{"a valueless name", "readonly d; declare -p d\n", "declare -r d\n", ""},
		{"a valueless kind letter over a scalar", "g=1; readonly -a g; declare -p g\n", "declare -r g=\"1\"\n", ""},
		{"a frozen name", "e=1; readonly e; readonly e=2; echo st=$?\n", "st=1\n", "bash: line 1: e: readonly variable\n"},
		{"a function", "f() { :; }; readonly -f f; readonly -f\n", "f () \n{ \n    :\n}\ndeclare -fr f\n", ""},
		{"an append to a local", "z() { local w=1; readonly w+=3; declare -p w; }; z\n", "declare -r w=\"13\"\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, errs := runBashSplit(t, c.src)
			if out != c.out || errs != c.errs {
				t.Errorf("out %q err %q, want %q and %q", out, errs, c.out, c.errs)
			}
		})
	}
}
