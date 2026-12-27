// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A declaration utility handed a name that is a reference into a cycle has
// nowhere to carry its letters: the operand decides what it costs. A valueless
// operand warns twice (once with `export -n`) and goes on at 0, and nothing is
// marked; one with a value is `export` or `readonly` warning three times and
// failing at 1, or `declare` warning twice at 0, and the reference is left as
// it was either way. A function's local over the cycle warns twice and is
// made.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical (#7891). See Runner.declarationOverACycle and
// Runner.localOverACycle.
func TestADeclarationOverACycleMarksNothing(t *testing.T) {
	const cycle = "declare -n a=b b=a; "
	const after = "; echo after $?; declare -p a b"
	const untouched = "declare -n a=\"b\"\ndeclare -n b=\"a\"\n"
	for _, tc := range []struct {
		name, src string
		warns     int
		tail      string // what the output ends with after the warnings
	}{
		{"exported", cycle + "export a=1" + after, 3, "after 1\n" + untouched},
		{"made readonly", cycle + "readonly a=1" + after, 3, "after 1\n" + untouched},
		{"exported, appended", cycle + "export a+=1" + after, 3, "after 1\n" + untouched},
		{"export -n with a value", cycle + "export -n a=1" + after, 2, "after 1\n" + untouched},
		{"exported, valueless", cycle + "export a" + after, 2, "after 0\n" + untouched},
		{"readonly, valueless", cycle + "readonly a" + after, 2, "after 0\n" + untouched},
		{"export -n", cycle + "export -n a" + after, 1, "after 0\n" + untouched},
		{"export -p", cycle + "export -p a" + after, 2, "after 0\n" + untouched},
		{"declare", cycle + "declare a" + after, 2, "after 0\n" + untouched},
		{"typeset", cycle + "typeset a" + after, 2, "after 0\n" + untouched},
		{"declare -x", cycle + "declare -x a" + after, 2, "after 0\n" + untouched},
		{"declare -r", cycle + "declare -r a" + after, 2, "after 0\n" + untouched},
		{"declare -i", cycle + "declare -i a" + after, 2, "after 0\n" + untouched},
		{"declare +x", cycle + "declare +x a" + after, 2, "after 0\n" + untouched},
		{"declare -x with a value", cycle + "declare -x a=1" + after, 2, "after 0\n" + untouched},
		{"declare -r with a value", cycle + "declare -r a=1" + after, 2, "after 0\n" + untouched},
		{"declare -g in a function", cycle + "g(){ declare -gx a; echo in $?; }; g" + after, 2, "in 0\nafter 0\n" + untouched},
		{"export in a function", cycle + "g(){ export a=1; echo in $?; }; g" + after, 3, "in 1\nafter 0\n" + untouched},
		{"a local", cycle + "g(){ local a=1; echo in $a; }; g" + after, 2, "in 1\nafter 0\n" + untouched},
		{"a valueless local", cycle + "g(){ local a; declare -p a; }; g" + after, 2, "declare -- a\nafter 0\n" + untouched},
		{"declare in a function", cycle + "g(){ declare a=1; echo in $a; }; g" + after, 2, "in 1\nafter 0\n" + untouched},
		{"a local, twice", cycle + "g(){ local a=1; local a=2; echo in $a; }; g" + after, 2, "in 2\nafter 0\n" + untouched},
		{"a callee's local", cycle + "h(){ local a=1; g; }; g(){ local a=2; echo in $a; }; h" + after, 2, "in 2\nafter 0\n" + untouched},
		// Controls: a reference that reaches a variable takes the letters
		// through it, and redeclaring the reference itself says nothing.
		{"not a cycle", "declare -n a=c; export a=5; echo after $?; declare -p a c", 0, "after 0\ndeclare -n a=\"c\"\ndeclare -x c=\"5\"\n"},
		{"declare -n", cycle + "declare -n a=c" + after, 0, "after 0\ndeclare -n a=\"c\"\ndeclare -n b=\"a\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, tc.src)
			if got := strings.Count(out, "warning: a: circular name reference"); got != tc.warns {
				t.Errorf("%s\n warned %d times, want %d:\n%s", tc.src, got, tc.warns, out)
			}
			rest := out
			if i := strings.LastIndex(out, "circular name reference\n"); i >= 0 {
				rest = out[i+len("circular name reference\n"):]
			}
			if rest != tc.tail || st != 0 {
				t.Errorf("%s\n= %q at %d, want %q at 0 (whole output %q)", tc.src, rest, st, tc.tail, out)
			}
		})
	}
}
