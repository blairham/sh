// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// A reference cycle a function builds out of its own locals resolves
// outward, as `local -n x=x` does: a write lands on the shell's own cell with
// the depth warning, and a read answers that cell with the circular one.
// **Whose cycle it is decides where the write goes**: at the top level the
// same two names refuse the write.
//
// Each row is a transcript measured 2026-12-27 on GNU bash 5.3.20, `-c` with
// `X` as `$0`, five runs a row with every run identical, as `x=G; g(){
// declare -n x=y y=x; LINE; echo "in $?"; }; g; declare -p x`. C is the
// circular warning and D the depth one. Before this every write was refused,
// nothing was stored anywhere, and `x[1]=z` ended the script (#7911).
//
// The minimal pair is the first two rows: the same two statements at the top
// level and inside the call.
func TestAFunctionsOwnCycleResolvesOutward(t *testing.T) {
	t.Parallel()
	const (
		c = "X: line 1: warning: x: circular name reference\n"
		d = "X: line 1: warning: x: maximum nameref depth (8) exceeded\n"
	)
	for _, tc := range []struct {
		name, line, want string
		code             int
	}{
		{"pair: inside the call", `x=1`, d + "in 0\ndeclare -- x=\"1\"\n", 0},
		{"export with a value", `export x=1`, d + c + "in 0\ndeclare -x x=\"1\"\n", 0},
		{"readonly with a value", `readonly x=1`, d + c + "in 0\ndeclare -r x=\"1\"\n", 0},
		{"export alone", `export x`, c + "in 0\ndeclare -x x=\"G\"\n", 0},
		{"read", `read x <<< v`, d + "in 0\ndeclare -- x=\"v\"\n", 0},
		{"a for loop", `for x in q; do echo body; done`, d + "body\nin 0\ndeclare -- x=\"q\"\n", 0},
		{"let", `let x=1`, c + d + "in 0\ndeclare -- x=\"1\"\n", 0},
		{"an array literal", `x=(1)`, c + "in 0\ndeclare -a x=([0]=\"1\")\n", 0},
		{"an element", `x[1]=z`, c + c + "in 0\ndeclare -a x=([0]=\"G\" [1]=\"z\")\n", 0},
		{
			"a declaration that cannot aim", `declare x=1`,
			c + c + "X: line 1: declare: `1': invalid variable name for name reference\nin 1\ndeclare -- x=\"G\"\n", 0,
		},
		{"a declaration that aims", `declare x=foo`, c + c + "in 0\ndeclare -- x=\"G\"\n", 0},
		{"a read", `echo "[$x]"`, c + "[G]\nin 0\ndeclare -- x=\"G\"\n", 0},
		{"an append", `x+=a`, d + "in 0\ndeclare -- x=\"Ga\"\n", 0},
		{"printf -v", `printf -v x v`, d + "in 0\ndeclare -- x=\"v\"\n", 0},
		{
			"the other member", `y=1`,
			"X: line 1: warning: y: maximum nameref depth (8) exceeded\nin 0\ndeclare -- x=\"G\"\n", 0,
		},
		{"a frozen cell", `readonly x=1; x=2`, d + c + d + "X: line 1: x: readonly variable\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := `x=G; g(){ declare -n x=y y=x; ` + tc.line + `; echo "in $?"; }; g; declare -p x`
			var both bytes.Buffer
			code := driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
			if got := both.String(); got != tc.want || code != tc.code {
				t.Errorf("%q at %d, want %q at %d", got, code, tc.want, tc.code)
			}
		})
	}
}

// The control half of the pair: at the top level the same cycle refuses the
// write and ends the script at 1. Measured with the rows above.
func TestACycleTheCallDidNotMakeIsNotResolvedOutward(t *testing.T) {
	t.Parallel()
	var both bytes.Buffer
	code := driver.MainArgs(bashShell(&both, &both),
		[]string{"bash", "-c", `x=G; declare -n x=y y=x; x=1; echo "in $?"`, "X"})
	if want := "X: line 1: warning: x: circular name reference\n"; both.String() != want || code != 1 {
		t.Errorf("%q at %d, want %q at 1", both.String(), code, want)
	}
}

// The self reference's own rows that this change reached, which every row
// above shares: the container writes, the attribute words and the
// declaration's aim all resolve outward over `local -n x=x` too. Measured
// with the rows above, `local -n x=x` in place of the cycle; the
// declaration's own two warnings are left out of each want.
func TestASelfReferenceResolvesOutwardForContainersAndAttributes(t *testing.T) {
	t.Parallel()
	const (
		c    = "X: line 1: warning: x: circular name reference\n"
		d    = "X: line 1: warning: x: maximum nameref depth (8) exceeded\n"
		decl = "X: line 1: local: warning: x: circular name reference\n" + c
	)
	for _, tc := range []struct{ line, want string }{
		{`x[1]=z`, c + c + "in 0\ndeclare -a x=([0]=\"G\" [1]=\"z\")\n"},
		{`x=(1 2)`, c + "in 0\ndeclare -a x=([0]=\"1\" [1]=\"2\")\n"},
		{`export x=1`, d + c + "in 0\ndeclare -x x=\"1\"\n"},
		{`readonly x`, c + "in 0\ndeclare -r x=\"G\"\n"},
		{`let x=1`, c + d + "in 0\ndeclare -- x=\"1\"\n"},
		{`declare x=foo`, c + c + "in 0\ndeclare -- x=\"G\"\n"},
		{`declare x+=foo; declare -p x`, c + c + "declare -n x=\"xfoo\"\nin 0\ndeclare -- x=\"G\"\n"},
	} {
		src := `x=G; g(){ local -n x=x; ` + tc.line + `; echo "in $?"; }; g; declare -p x`
		var both bytes.Buffer
		driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
		if got, ok := strings.CutPrefix(both.String(), decl); !ok || got != tc.want {
			t.Errorf("%s:\n%q, want %q", tc.line, both.String(), decl+tc.want)
		}
	}
}
