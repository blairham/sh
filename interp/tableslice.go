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
// Only a table: an indexed array counts back from one past its highest
// subscript in every dialect (see sparseSliceOffset), and the positional
// parameters from the end.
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

// sparseSliceOffset is the element a slice of a whole indexed array starts
// at, for an array with gaps in it: the offset names a **subscript**, so the
// slice starts at the first element whose subscript is at least the offset,
// and a negative offset counts back from one past the highest subscript. The
// length still counts elements. Measured 2026-12-27 on ksh93u+ 2012-08-01,
// bash 5.3.20 and bash 3.2.57, `-c`, five runs a row, all three agreeing
// (#7842):
//
//	a=(p q r); unset 'a[1]'; echo "${a[@]:2}" "${a[@]: -2}"   r r
//	a=(p q r s); unset 'a[0]'; echo "${a[@]:1}"               q r s
//	a=(p q r); a[5]=s; echo "${a[@]:4}" "${a[@]: -2}"         s s
//	a=(p q r); a[5]=s; a[9]=t; echo "${a[@]:1:3}"             q r s
//	… echo "${a[@]: -6:2}"                                    s t
//
// Not an axis: an array without gaps has its subscripts in its positions, so
// the two counts agree there, and the dialect whose arrays have no gaps
// (Semantics.ArraysAreSparse) lists every position in between. off is
// returned as it is for anything else — a table, the positional parameters,
// an indirection — and for an array whose subscripts do not line up with the
// elements read.
func (r *Runner) sparseSliceOffset(e *syntax.ParamExpr, elems []string, off int) int {
	if e.Indirect || e.Name == "@" || e.Name == "*" || !r.wholeArrayIndex(e) {
		return off
	}
	name := r.throughNamerefName(e.Name)
	if r.assocDeclared(name) {
		return off
	}
	a, ok := r.arraysLookup(name)
	if !ok || !r.arrayHasGaps(a) {
		return off
	}
	keys := r.arrayKeys(a)
	if len(keys) != len(elems) || len(keys) == 0 {
		return off
	}
	at := off
	if off < 0 {
		at = keys[len(keys)-1] + 1 + off
		if at < 0 {
			// Before the first subscript: what that is, each dialect's
			// slice of a dense array already says, and a dense array is
			// where it is left to say it.
			return off
		}
	}
	for i, k := range keys {
		if k >= at {
			return i
		}
	}
	return len(keys)
}
