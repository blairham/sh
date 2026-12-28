// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package bash_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/blairham/sh/driver"
)

// TestAValueOperatorThroughAnOutwardReferenceReadsTheShellsOwnCell holds what
// an operator on the value says and answers through a reference that resolves
// outward. A slice of a whole subscript slices the shell's own list, counting
// its subscripts. Every operator that works on the value reads the cell
// again, which says the warning again: two more for an element, or for the
// plain name over a scalar; one more for the plain name over a list and for a
// whole list. An unset value, an empty list and a pattern removal on an empty
// value add nothing, and neither does a test operator (#7955).
//
// Measured 2026-12-27 on GNU bash 5.3.20, `-c` with `X` as `$0`, five runs a
// row with every run identical, over the cycle, the self reference and the
// cycle through the shell's own reference. The self reference's declaration
// says its own pair first.
func TestAValueOperatorThroughAnOutwardReferenceReadsTheShellsOwnCell(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name, cell, line string
		warnings         int
		out              string
	}{
		{"a slice of the list", `x=(ab 78)`, `"${x[@]:1}"`, 3, "[78]"},
		{"the joined slice", `x=(ab 78)`, `"${x[*]:1}"`, 3, "[78]"},
		{"a slice with a length", `x=(ab 78)`, `"${x[@]:0:1}"`, 3, "[ab]"},
		{"a slice from the end", `x=(ab 78)`, `"${x[@]: -1}"`, 3, "[78]"},
		{"a slice of a list with a gap", `x=([1]=q)`, `"${x[@]:1}"`, 3, "[q]"},
		{"a slice of an empty list", `x=()`, `"${x[@]:1}"`, 2, "[]"},
		{"a slice of a scalar", `x=ab`, `"${x[@]:1}"`, 3, "[b]"},
		{"a removal over the list", `x=(ab 78)`, `"${x[@]#a}"`, 3, "[b 78]"},
		{"a removal over empty elements", `x=("" "")`, `"${x[@]#a}"`, 3, "[ ]"},
		{"a case change over the list", `x=(ab 78)`, `"${x[@]^}"`, 3, "[Ab 78]"},
		{"an element substring", `x=(ab 78)`, `"${x[0]:1}"`, 4, "[b]"},
		{"an element case change", `x=(ab 78)`, `"${x[0]^}"`, 4, "[Ab]"},
		{"an element removal", `x=(ab 78)`, `"${x[0]#a}"`, 4, "[b]"},
		{"a removal on an empty element", `x=("" "")`, `"${x[0]#a}"`, 2, "[]"},
		{"a substring of an empty element", `x=("" "")`, `"${x[0]:1}"`, 4, "[]"},
		{"an element that is unset", `x=()`, `"${x[0]:1}"`, 2, "[]"},
		{"the name's substring over a list", `x=(ab 78)`, `"${x:1}"`, 2, "[b]"},
		{"the name's substring over a scalar", `x=ab`, `"${x:1}"`, 3, "[b]"},
		{"the name's quoting over a scalar", `x=ab`, `"${x@Q}"`, 3, "['ab']"},
		{"the name's removal over an empty scalar", `x=`, `"${x#a}"`, 1, "[]"},
		{"the name's replacement over an empty scalar", `x=`, `"${x/a/Q}"`, 3, "[]"},
		{"a default", `x=(ab 78)`, `"${x:-d}"`, 1, "[ab]"},
		{"an element default", `x=(ab 78)`, `"${x[0]:-d}"`, 2, "[ab]"},
		{"a plain element", `x=(ab 78)`, `"${x[1]}"`, 2, "[78]"},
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
				src := row.cell + "; " + sh.decl + `echo "[` + strings.Trim(row.line, `"`) + `]"; }; g`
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
