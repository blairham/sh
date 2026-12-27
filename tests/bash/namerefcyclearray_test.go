// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"strings"
	"testing"
)

// A write that makes a container of a name that is a reference into a cycle
// makes the name that container: the reference is given up with the cycle's
// warning rather than the attribute's, and the reference's partner is left
// aimed at it. How many times it is said is the route's: once for a literal
// or a filling builtin, twice for an element, three times for a literal
// standing as a declaration operand with no container letter.
//
// Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical (#7891). See Runner.arrayWriteOverACycle.
func TestAContainerOverACycleTakesTheName(t *testing.T) {
	const cycle = "declare -n a=b b=a; "
	const after = "; echo after $?; declare -p a b"
	const partner = "declare -n b=\"a\"\n"
	for _, tc := range []struct {
		name, src string
		warns     int
		tail      string // what the output ends with after the warnings
	}{
		{"a literal", cycle + "a=(1 2)" + after, 1, "after 0\ndeclare -a a=([0]=\"1\" [1]=\"2\")\n" + partner},
		{"an appended literal", cycle + "a+=(1)" + after, 1, "after 0\ndeclare -a a=([0]=\"1\")\n" + partner},
		{"an empty literal", cycle + "a=()" + after, 1, "after 0\ndeclare -a a=()\n" + partner},
		{"an element", cycle + "a[1]=x" + after, 2, "after 0\ndeclare -a a=([1]=\"x\")\n" + partner},
		{"an appended element", cycle + "a[1]+=x" + after, 2, "after 0\ndeclare -a a=([1]=\"x\")\n" + partner},
		{"an element in a function", cycle + "f(){ a[1]=x; }; f" + after, 2, "after 0\ndeclare -a a=([1]=\"x\")\n" + partner},
		{"declare -a", cycle + "declare -a a" + after, 1, "after 0\ndeclare -a a\n" + partner},
		{"declare -A", cycle + "declare -A a" + after, 1, "after 0\ndeclare -A a\n" + partner},
		{"declare -ai", cycle + "declare -ai a" + after, 1, "after 0\ndeclare -ai a\n" + partner},
		{"declare -a with a literal", cycle + "declare -a a=(1)" + after, 1, "after 0\ndeclare -a a=([0]=\"1\")\n" + partner},
		{"declare -a with a word", cycle + "declare -a a=x" + after, 1, "after 0\ndeclare -a a=([0]=\"x\")\n" + partner},
		{"declare with a literal", cycle + "declare a=(1)" + after, 3, "after 0\ndeclare -a a=([0]=\"1\")\n" + partner},
		{"declare -x with a literal", cycle + "declare -x a=(1)" + after, 3, "after 0\ndeclare -ax a=([0]=\"1\")\n" + partner},
		{"export with a literal", cycle + "export a=(1)" + after, 3, "after 0\ndeclare -ax a=([0]=\"1\")\n" + partner},
		{"readonly with a literal", cycle + "readonly a=(1)" + after, 3, "after 0\ndeclare -ar a=([0]=\"1\")\n" + partner},
		{"readonly -a with a literal", cycle + "readonly -a a=(1)" + after, 1, "after 0\ndeclare -ar a=([0]=\"1\")\n" + partner},
		{"readonly -a with a word", cycle + "readonly -a a=x" + after, 1, "after 0\ndeclare -ar a=([0]=\"x\")\n" + partner},
		{"read -a", cycle + "read -a a <<< 'x y'" + after, 1, "after 0\ndeclare -a a=([0]=\"x\" [1]=\"y\")\n" + partner},
		{"mapfile", cycle + "mapfile -t a <<< x" + after, 1, "after 0\ndeclare -a a=([0]=\"x\")\n" + partner},
		// Controls: a valueless `readonly -a` or `export -a` applies nothing
		// and keeps the reference, and a reference that reaches an array is
		// written through.
		{"readonly -a, valueless", cycle + "readonly -a a" + after, 2, "after 0\ndeclare -n a=\"b\"\n" + partner},
		{"export -a, valueless", cycle + "export -a a" + after, 2, "after 0\ndeclare -n a=\"b\"\n" + partner},
		{"not a cycle", "declare -n r=v; r=(1); r[2]=z; declare -p r v", 0, "declare -n r=\"v\"\ndeclare -a v=([0]=\"1\" [2]=\"z\")\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, st := answersRun(t, tc.src)
			if got := strings.Count(out, "warning: a: circular name reference"); got != tc.warns {
				t.Errorf("%s\n warned %d times, want %d:\n%s", tc.src, got, tc.warns, out)
			}
			if strings.Contains(out, "removing nameref attribute") {
				t.Errorf("%s\n said the attribute's warning:\n%s", tc.src, out)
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
