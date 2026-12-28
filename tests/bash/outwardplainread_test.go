// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestThePlainNameThroughAnOutwardReferenceReadsTheShellsOwnCell holds what
// the plain name, and the attribute transform, read through a reference that
// resolves outward: the shell's own cell, as any name reads it. The plain
// name is element 0 of a list, and unset where that is, and a table's key 0;
// `@a` is that cell's letters. The transform also says one warning fewer than
// its figure over a whole subscript, and over the plain name when the cell
// was given a list (#7975).
//
// Measured 2026-12-28 on GNU bash 5.3.20, `-c` with `X` as `$0`, five runs a
// row with every run identical, over the cycle, the self reference and the
// cycle through the shell's own reference. The self reference's declaration
// says its own pair first.
func TestThePlainNameThroughAnOutwardReferenceReadsTheShellsOwnCell(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name, cell, line string
		warnings         int
		out              string
	}{
		{"a list with no element 0", `x=([1]=q)`, `${x}`, 1, "[]"},
		{"its default", `x=([1]=q)`, `${x-d}`, 1, "[d]"},
		{"its alternative", `x=([1]=q)`, `${x+p}`, 1, "[]"},
		{"its length", `x=([1]=q)`, `${#x}`, 1, "[0]"},
		{"its quoting", `x=([1]=q)`, `${x@Q}`, 1, "[]"},
		{"its case change", `x=([1]=q)`, `${x^}`, 1, "[]"},
		{"an empty list's default", `x=()`, `${x-d}`, 1, "[d]"},
		{"an empty list's quoting", `x=()`, `${x@Q}`, 1, "[]"},
		{"a table's key 0", `declare -A x=([k]=ab [0]=)`, `${x+p}`, 1, "[p]"},
		{"a table's key 0 quoted", `declare -A x=([k]=ab [0]=)`, `${x@Q}`, 2, "['']"},
		{"a table's key 0 substring", `declare -A x=([k]=ab [0]=)`, `${x:1}`, 2, "[]"},
		{"a list's letters", `x=(ab 78)`, `${x@a}`, 2, "[a]"},
		{"an element's letters", `x=(ab 78)`, `${x[0]@a}`, 4, "[a]"},
		{"every element's letters", `x=(ab 78)`, `${x[@]@a}`, 3, "[a a]"},
		{"an empty list's letters", `x=()`, `${x@a}`, 2, "[a]"},
		{"a table's letters", `declare -A x=([k]=ab)`, `${x@a}`, 2, "[A]"},
		{"an integer's letters", `declare -i x=3`, `${x@a}`, 3, "[i]"},
		{"a valueless list's letters", `declare -a x`, `${x@a}`, 3, "[a]"},
		{"a scalar's letters over every element", `x=ab`, `${x[@]@a}`, 3, "[]"},
		{"no cell's letters over every element", `:`, `${x[@]@a}`, 4, "[]"},
		{"a list's element 0", `x=(ab 78)`, `${x}`, 1, "[ab]"},
		{"a scalar", `x=ab`, `${x}`, 1, "[ab]"},
	}
	const c = "X: line 1: warning: x: circular name reference\n"
	shapes := []struct{ name, decl, prefix string }{
		{"cycle", `g(){ declare -n x=y y=x; `, ""},
		{"self", `g(){ local -n x=x; `, "X: line 1: local: warning: x: circular name reference\n" + c},
		{"mixed", `declare -n y=x; g(){ declare -n x=y; `, ""},
	}
	for _, sh := range shapes {
		for _, row := range rows {
			t.Run(sh.name+"/"+row.name, func(t *testing.T) {
				t.Parallel()
				src := row.cell + "; " + sh.decl + `echo "[` + row.line + `]"; }; g`
				var both bytes.Buffer
				driver.MainArgs(bashShell(&both, &both), []string{"bash", "-c", src, "X"})
				want := sh.prefix + strings.Repeat(c, row.warnings) + row.out + "\n"
				if both.String() != want {
					t.Errorf("%s\n%q, want %q", src, both.String(), want)
				}
			})
		}
	}
}
