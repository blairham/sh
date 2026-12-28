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
//
// And unless the dialect counts a table's words from one, where the offset is
// moved to the position it means counted from zero: n words down, `${x[@]:1}`
// starts at the first word as `${x[@]:0}` does, and `${x[@]: -(n+1)}` at the
// first as `${x[@]: -n}` does. See Semantics.TableSliceCountsFromOne (#7982).
func (r *Runner) tableSliceOffset(e *syntax.ParamExpr, off, n int) int {
	if !r.slicesAWholeTable(e) {
		return off
	}
	if off < 0 && r.ask(r.sem().NegativeTableSliceOffsetIsItsMagnitude,
		"a negative offset in a slice of a table reading as its magnitude") {
		off = -off
	}
	if (off > 0 || off == -n-1) && r.ask(r.sem().TableSliceCountsFromOne,
		"a slice of a table counting its words from one") {
		if off > 0 {
			return off - 1
		}
		return -n
	}
	return off
}

// tableSliceLength is the number of words a slice of a whole table takes for
// a length of n: n itself, unless n is 0 and the dialect counts a table's
// words from one, where a length of 0 still takes one word. Measured
// 2026-12-28 on bash 5.3.20, `-c`, five runs a row, every run identical:
// `declare -A x=([k]=ab); echo "[${x[@]:1:0}]"` is `[ab]`, and with three
// keys `"${m[@]:0:0}"` is one field. See Semantics.TableSliceCountsFromOne.
func (r *Runner) tableSliceLength(e *syntax.ParamExpr, n int) int {
	if n == 0 && r.slicesAWholeTable(e) && r.ask(r.sem().TableSliceCountsFromOne,
		"a slice of a table counting its words from one") {
		return 1
	}
	return n
}

// slicesAWholeTable reports whether e slices every word of a table, read
// through a reference the way the words were. assocDeclared's walk warns
// about nothing: the read of the words already has.
func (r *Runner) slicesAWholeTable(e *syntax.ParamExpr) bool {
	return !e.Indirect && r.wholeArrayIndex(e) && r.assocDeclared(e.Name)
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
