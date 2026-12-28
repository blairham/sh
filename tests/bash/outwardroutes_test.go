// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// A reference that resolves outward is the shell's own cell on every route:
// the arrays `read -a` and `mapfile` fill, the prefix, a valueless
// declaration, a declaration's refused or integer value, the `+n` letter,
// element reads and the child's environment, as scalar writes and container
// stores already were (#7911).
//
// Each row is a transcript measured 2026-12-27 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical, in three shapes:
//
//	cycle   x=G; g(){ declare -n x=y y=x; LINE; echo "in $?"; }; g; declare -p x
//	self    the same with `local -n x=x` in place of the cycle
//	mixed   declare -n y=x; x=G; g(){ declare -n x=y; LINE; …
//
// The want is the cycle's. The self reference says the declaration's own two
// warnings first and is otherwise the same line for line; the mixed cycle,
// one member of which no call took over, is the same with every depth
// warning gone — **where the walk starts decides it**. C is the circular
// warning and D the depth one (#7932).
func TestAReferenceResolvingOutwardIsTheShellsOwnCellOnEveryRoute(t *testing.T) {
	t.Parallel()
	const (
		c    = "X: line 1: warning: x: circular name reference\n"
		d    = "X: line 1: warning: x: maximum nameref depth (8) exceeded\n"
		bad1 = "X: line 1: declare: `1': invalid variable name for name reference\n"
		g    = "in 0\ndeclare -- x=\"G\"\n"
	)
	rows := []struct{ name, line, want string }{
		{"mapfile", `mapfile x < /dev/null`, c + "in 0\ndeclare -a x=()\n"},
		{"read -a", `read -a x <<< "a b"`, c + "in 0\ndeclare -a x=([0]=\"a\" [1]=\"b\")\n"},
		{"a prefix", `x=1 /usr/bin/printenv x`, c + "1\n" + g},
		{"a valueless letter", `declare -x x; declare -p x`, c + c + "declare -nx x=\"REF\"\n" + g},
		{"a valueless reference letter", `declare -n x`, c + c + c + g},
		{"the reference letter off", `declare +n x; declare -p x`, c + c + "declare -- x=\"REF\"\n" + g},
		{"a refused value takes its letter", `declare -x x=1; declare -p x`, c + c + bad1 + "declare -n x=\"REF\"\n" + g},
		{"an integer value", `declare -i x=foo; echo "st $?"; declare -p x`, c + c + "st 1\ndeclare -in x=\"REF\"\n" + g},
		{"an integer value that is no name", `declare -i x=1; declare -p x`, c + c + bad1 + "declare -n x=\"REF\"\n" + g},
		{
			"element reads", `x[1]=z; echo "[${x[1]}] [${x[@]}] [${!x[@]}] [${#x[@]}]"`,
			strings.Repeat(c, 8) + "[z] [G z] [0 1] [2]\nin 0\ndeclare -a x=([0]=\"G\" [1]=\"z\")\n",
		},
		{"the environment after export", `export x=1; /usr/bin/printenv x`, d + c + "1\nin 0\ndeclare -x x=\"1\"\n"},
		{"the environment after a bare export", `export x; /usr/bin/printenv x`, c + "G\nin 0\ndeclare -x x=\"G\"\n"},
		{"a write", `x=1`, d + "in 0\ndeclare -- x=\"1\"\n"},
	}
	shapes := []struct {
		name, decl, ref, prefix string
		mixed                   bool
	}{
		{"cycle", `x=G; g(){ declare -n x=y y=x; `, "y", "", false},
		{"self", `x=G; g(){ local -n x=x; `, "x", "X: line 1: local: warning: x: circular name reference\n" + c, false},
		{"mixed", `declare -n y=x; x=G; g(){ declare -n x=y; `, "y", "", true},
	}
	for _, sh := range shapes {
		for _, row := range rows {
			t.Run(sh.name+"/"+row.name, func(t *testing.T) {
				t.Parallel()
				want := sh.prefix + strings.ReplaceAll(row.want, "REF", sh.ref)
				if sh.mixed {
					want = strings.ReplaceAll(want, d, "")
				}
				src := sh.decl + row.line + `; echo "in $?"; }; g; declare -p x`
				var both bytes.Buffer
				code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
				if got := both.String(); got != want || code != 0 {
					t.Errorf("%s\n%q at %d, want %q at 0", src, got, code, want)
				}
			})
		}
	}
}

// A mixed cycle's scalar write lands where the reference no call took over
// points, which is not always where the walk started, and its read answers
// the start: `y` here is the call's own, the shell's own `z` points at `x`,
// and `y=1` writes the shell's own x while `$y` reads the shell's own y.
// Measured with the rows above (#7932).
func TestAMixedCyclesWriteLandsWhereTheShellsOwnReferencePoints(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ line, want string }{
		{`y=1`, "in 0\ndeclare -- x=\"1\"\ndeclare -- y=\"Y\"\n"},
		{`echo "[$y]"`, "X: line 1: warning: y: circular name reference\n[Y]\nin 0\ndeclare -- x=\"G\"\ndeclare -- y=\"Y\"\n"},
	} {
		src := `declare -n z=x; x=G; y=Y; g(){ declare -n x=y y=z; ` + tc.line + `; echo "in $?"; }; g; declare -p x y`
		var both bytes.Buffer
		driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
		if both.String() != tc.want {
			t.Errorf("%s:\n%q, want %q", tc.line, both.String(), tc.want)
		}
	}
}

// An arithmetic store into a reference that is itself the shell's own cell
// fails nothing, where the scalar write ends the script: the declaration's
// pair, the store's two circular warnings, and the expression's own status.
// Measured with the rows above (#7932).
func TestAnArithmeticStoreIntoAClosedSelfReferenceFailsNothing(t *testing.T) {
	t.Parallel()
	const (
		c    = "X: line 1: warning: x: circular name reference\n"
		decl = "X: line 1: declare: warning: x: circular name reference\n" + c
	)
	for _, tc := range []struct{ line, want string }{
		{`let x=1`, decl + c + c + "in 0\n"},
		{`let x=0`, decl + c + c + "in 1\n"},
		{`echo $((x=3))`, decl + c + c + "3\nin 0\n"},
	} {
		src := `x=G; g(){ declare -gn x=x; ` + tc.line + `; echo "in $?"; }; g`
		var both bytes.Buffer
		code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
		if both.String() != tc.want || code != 0 {
			t.Errorf("%s:\n%q at %d, want %q at 0", tc.line, both.String(), code, tc.want)
		}
	}
}

// The shell's own cycle keeps its reference when `+n` names it: the pair is
// said and nothing comes off. Measured with the rows above (#7932).
func TestThePlusReferenceLetterLeavesTheShellsOwnCycle(t *testing.T) {
	t.Parallel()
	var both bytes.Buffer
	driver.MainArgs(bashShell(&both, &both),
		[]string{"bash", "-c", `declare -n x=y y=x; declare +n x; echo "in $?"; declare -p x`, "X"})
	const c = "X: line 1: warning: x: circular name reference\n"
	if want := c + c + "in 0\ndeclare -n x=\"y\"\n"; both.String() != want {
		t.Errorf("%q, want %q", both.String(), want)
	}
}
