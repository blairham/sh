// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// tableSliceOffset is the offset a slice of a whole table starts at, which is
// the offset as written unless it is negative and the dialect reads a
// negative offset over a table as its magnitude: `typeset -A m=([x]=p [y]=q
// [z]=r); echo "${m[@]: -1}"` is `q r` there. See
// Semantics.NegativeTableSliceOffsetIsItsMagnitude (#7839).
//
// Only a table: an indexed array, sparse or not, counts back from the end in
// every dialect, and so do the positional parameters.
func (r *Runner) tableSliceOffset(e *syntax.ParamExpr, off int) int {
	if off >= 0 || e.Indirect || !r.wholeArrayIndex(e) || !r.assocDeclared(r.throughNamerefName(e.Name)) {
		return off
	}
	if !r.ask(r.sem().NegativeTableSliceOffsetIsItsMagnitude,
		"a negative offset in a slice of a table reading as its magnitude") {
		return off
	}
	return -off
}
