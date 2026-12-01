// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// absentNamePairEvaluates works out a subscript written as a pair on a name
// that holds nothing, for what it does: there is no element for it to name,
// and the arithmetic in it still runs. In the dialect that reads the comma as
// a range both ends are evaluated, the low one first; elsewhere the comma is
// the arithmetic operator and the whole text is one expression.
//
// Measured 2026-10-31 and again 2026-12-01 under `-c`, `x` never created:
// `i=0; : ${x[i++,1]}; echo $i` is 1 in bash 5.3.20, bash 3.2.57, ksh93u+ and
// zsh 5.9.2, the same as over `x=(a b)`; this shell left it at 0 in every
// dialect, because a pair returned before anything was read (#7194).
//
// An empty low end is left to absentNameSubscriptBeforeTheFirstElement in the
// dialects without ranges, which refuses `${x[,i++]}` as it was already
// refusing it. In the dialect with ranges an empty end is the empty
// expression that dialect refuses, measured `bad math expression: empty
// string` at 1 in zsh.
func (r *Runner) absentNamePairEvaluates(e *syntax.ParamExpr, idx, lo, hi string) {
	if r.sem().SubscriptCommaIsARange != Yes {
		if lo == "" {
			return
		}
		r.subscriptIndexAsWritten(r.writtenSubscript(e, idx), idx)
		return
	}
	for _, end := range []string{lo, hi} {
		if r.refusesEmptySubscriptText(end) {
			return
		}
		if _, ok := r.subscriptIndexAsWritten(end, end); !ok {
			return
		}
	}
}

// absentNameRangeEvaluates is absentNamePairEvaluates for a pair the parser
// separated, in the grammar that does: each end is read as the range reads
// it, the low one first. An end carrying a flag group is passed over, because
// a search over a name holding nothing has nothing to search, and the other
// end still runs: measured, `${x[(r)a,i++]}` leaves i at 1 in zsh 5.9.2.
func (r *Runner) absentNameRangeEvaluates(rng *syntax.SubscriptRange) {
	for _, end := range []syntax.SubscriptEnd{rng.Lo, rng.Hi} {
		if end.Flags != nil {
			continue
		}
		if _, ok := r.endSubscriptValue(end.Text); !ok {
			return
		}
	}
}
