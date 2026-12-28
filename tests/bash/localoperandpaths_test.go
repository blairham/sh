// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import "testing"

// TestEveryLocalOperandPathDeclares walks the paths an operand of `local`
// takes through the builtin's full road — the one a line with letters, or a
// name with something standing under it, takes past the plain-line shortcut —
// and reads back what each left.
//
// It exists for #7907: a mutant that dropped the allexport mark from the plain
// store of that road survived every narrow test, because the tests that set
// `set -a` over a `local` all took the plain-line shortcut. Each row here is
// one branch of the road, so a refactor that loses a mark, a value or a kind on
// any of them fails a row of its own.
//
// Measured 2026-12-27 on bash 5.3.20 (`/opt/homebrew/bin/bash`), a script
// file, one line per row; the last row under `-c`.
func TestEveryLocalOperandPathDeclares(t *testing.T) {
	for _, c := range []struct{ name, src, out, errs string }{
		{"allexport over a letter", "set -a; f() { local -l w=AB; declare -p w; }; f\n", "declare -xl w=\"ab\"\n", ""},
		{"an append under a letter", "f() { local -i n=3; local -i n+=2; declare -p n; }; f\n", "declare -i n=\"5\"\n", ""},
		{"the readonly letter", "f() { local -r c=1; declare -p c; }; f\n", "declare -r c=\"1\"\n", ""},
		{"a reference", "t=1; f() { local -n r=t; r=5; }; f; echo \"t=$t\"\n", "t=5\n", ""},
		{"a quoted literal", "f() { local -a q=\"(1 2)\"; declare -p q; }; f\n", "declare -a q=([0]=\"1\" [1]=\"2\")\n", ""},
		{"an element", "f() { local a[1]=v; declare -p a; }; f\n", "declare -a a=([1]=\"v\")\n", ""},
		{"a valueless element", "f() { local 'b[1]'; declare -p b; }; f\n", "declare -a b\n", ""},
		{
			"the dash operand", "f() { local -; set -f; }; f; case $- in *f*) echo f;; *) echo nof;; esac\n",
			"nof\n", "",
		},
		{
			"the global letter", "f() { local -g G=1; }; f; declare -p G\n",
			"declare -- G=\"1\"\n", "",
		},
		{"the bare listing", "f() { local a=1 b=2; local; }; f\n", "declare -- a=\"1\"\ndeclare -- b=\"2\"\n", ""},
		{"the export letter", "f() { local -x e=1; declare -p e; }; f\n", "declare -x e=\"1\"\n", ""},
		{
			"a letter over two names", "f() { local -u s=ab s2; s2+=x; declare -p s s2; }; f\n",
			"declare -u s=\"AB\"\ndeclare -u s2=\"X\"\n", "",
		},
		{
			"outside a function", "local x=1; echo \"st=$?\"\n",
			"st=1\n", "bash: line 1: local: can only be used in a function\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, errs := runBashSplit(t, c.src)
			if out != c.out || errs != c.errs {
				t.Errorf("out %q err %q, want %q and %q", out, errs, c.out, c.errs)
			}
		})
	}
}
