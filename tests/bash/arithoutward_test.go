// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// An arithmetic element read or store through a reference that resolves
// outward reaches the shell's own array, as `${x[1]}` and `x[1]=z` do, and
// says as many circular warnings as **the access** decides: two for a read,
// three for a store, both for a compound store, and `let` one more per
// operand plus one more for a plain store whose right side reaches an
// element. An arithmetic scalar store onto the shell's own array says the
// circular warning where onto a scalar it says the depth one (#7939).
//
// Each row is a transcript measured 2026-12-27 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical, in the three shapes
// of TestAReferenceResolvingOutwardIsTheShellsOwnCellOnEveryRoute over
// `x=(a 7)`. Every row carries no depth warning, so the mixed cycle's want is
// the cycle's.
func TestArithmeticThroughAnOutwardReferenceReachesTheShellsOwnArray(t *testing.T) {
	t.Parallel()
	const c = "X: line 1: warning: x: circular name reference\n"
	cs := func(n int) string { return strings.Repeat(c, n) }
	const x7 = "declare -a x=([0]=\"a\" [1]=\"7\")\n"
	rows := []struct{ name, line, want string }{
		{"a read", `echo $((x[1]))`, cs(2) + "7\nin 0\n" + x7},
		{"a store", `(( x[1] = 3 ))`, cs(3) + "in 0\ndeclare -a x=([0]=\"a\" [1]=\"3\")\n"},
		{"a new element", `(( x[4] = 9 ))`, cs(3) + "in 0\ndeclare -a x=([0]=\"a\" [1]=\"7\" [4]=\"9\")\n"},
		{"a compound store", `(( x[1] += 3 ))`, cs(5) + "in 0\ndeclare -a x=([0]=\"a\" [1]=\"10\")\n"},
		{"a step", `(( x[1]++ ))`, cs(5) + "in 0\ndeclare -a x=([0]=\"a\" [1]=\"8\")\n"},
		{"a subscript reading the same array", `echo $(( x[x[1]-6] ))`, cs(4) + "7\nin 0\n" + x7},
		{"an expansion's subscript", `echo ${x[x[1]-6]}`, cs(4) + "7\nin 0\n" + x7},
		{"an assignment's subscript", `x[x[1]-6]=Q`, cs(4) + "in 0\ndeclare -a x=([0]=\"a\" [1]=\"Q\")\n"},
		{"let, a store reading an element", `let "x[0] = x[1]"`, cs(7) + "in 0\ndeclare -a x=([0]=\"7\" [1]=\"7\")\n"},
		{"let, two operands", `let "x[1]" "x[1]"`, cs(6) + "in 0\n" + x7},
		{"let, a compound store", `let "x[0] += x[1]"`, cs(8) + "in 0\ndeclare -a x=([0]=\"7\" [1]=\"7\")\n"},
		{
			"a compound store's read before its right side", `(( x[1] += 1/0 ))`,
			cs(2) + "X: line 1: ((: x[1] += 1/0 : division by 0 (error token is \"0 \")\nin 1\n" + x7,
		},
		{"a scalar store onto the array", `(( x = 3 ))`, cs(2) + "in 0\ndeclare -a x=([0]=\"3\" [1]=\"7\")\n"},
		{"let, two scalar stores", `let x=3 x=4`, cs(4) + "in 0\ndeclare -a x=([0]=\"4\" [1]=\"7\")\n"},
	}
	shapes := []struct{ name, decl, prefix string }{
		{"cycle", `x=(a 7); g(){ declare -n x=y y=x; `, ""},
		{"self", `x=(a 7); g(){ local -n x=x; `, "X: line 1: local: warning: x: circular name reference\n" + c},
		{"mixed", `declare -n y=x; x=(a 7); g(){ declare -n x=y; `, ""},
	}
	for _, sh := range shapes {
		for _, row := range rows {
			t.Run(sh.name+"/"+row.name, func(t *testing.T) {
				t.Parallel()
				src := sh.decl + row.line + `; echo "in $?"; }; g; declare -p x`
				var both bytes.Buffer
				code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
				if want := sh.prefix + row.want; both.String() != want || code != 0 {
					t.Errorf("%s\n%q at %d, want %q at 0", src, both.String(), code, want)
				}
			})
		}
	}
}

// Over a shell's own table the store says one fewer, and so does the
// element assignment, while the scalar arithmetic store stays the scalar's
// pair. Measured with the rows above over `declare -A x=([k]=5)`, cycle
// shape (#7939).
func TestArithmeticThroughAnOutwardReferenceReachesTheShellsOwnTable(t *testing.T) {
	t.Parallel()
	const (
		c = "X: line 1: warning: x: circular name reference\n"
		d = "X: line 1: warning: x: maximum nameref depth (8) exceeded\n"
	)
	for _, tc := range []struct{ line, want string }{
		{`(( x[k] = 3 ))`, c + c + "in 0\ndeclare -A x=([k]=\"3\" )\n"},
		{`echo $(( x[k] ))`, c + c + "5\nin 0\ndeclare -A x=([k]=\"5\" )\n"},
		{`x[k]=Q`, c + "in 0\ndeclare -A x=([k]=\"Q\" )\n"},
		{`(( x = 3 ))`, c + d + "in 0\ndeclare -A x=([0]=\"3\" [k]=\"5\" )\n"},
	} {
		src := `declare -A x=([k]=5); g(){ declare -n x=y y=x; ` + tc.line + `; echo "in $?"; }; g; declare -p x`
		var both bytes.Buffer
		code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
		if both.String() != tc.want || code != 0 {
			t.Errorf("%s:\n%q at %d, want %q at 0", tc.line, both.String(), code, tc.want)
		}
	}
}
