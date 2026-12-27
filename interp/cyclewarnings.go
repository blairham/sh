// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// How many times one expansion says `warning: a: circular name reference`.
//
// **The shape of the expansion decides, and the shape of the cycle does
// not.** Measured 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run
// identical, counting the warnings `: EXPR` writes (#7877):
//
//	$a  ${a:1}  ${a:-x}  ${#a}  ${a@Q}                       1
//	${a[0]}  ${a[@]}  "${a[@]}"  ${a[@]:1}  ${a[@]: -1}      2
//	${a[@]#x}  ${a[@]@K}  ${a[1]:-x}                         2
//	${#a[@]}  ${#a[1]}  ${!a[@]}                             1
//	${a@a}                                                   3
//	${a[@]@a}  ${a[1]@a}                                     4
//
// and the same figures for `declare -n a=b b=a`, a three-name cycle, the two
// declared the other way round, and two `local -n` inside a function. So one
// for the read, one more where a subscript names elements, and two more for
// the attribute transform.
//
// This engine resolves a name as often as its code happens to ask, and every
// ask warned: the slice above was 5, `${a[@]: -1}` 6, `${#a[@]}` 4. So the
// warnings are counted against the expansion they belong to rather than
// against the lookups — said up to its figure, and made up to it at the end
// where the engine asked fewer times than that.
func cycleWarningsOf(e *syntax.ParamExpr) int {
	n := 1
	if e.Index != nil && !e.Length && !e.Indirect {
		n++
	}
	if e.Op == syntax.ParamTransform && e.Transform == 'a' {
		n += 2
	}
	return n
}

// cycleWarnHold is the expansion the warnings are being counted for, and how
// many it has said.
type cycleWarnHold struct {
	e    *syntax.ParamExpr
	said int
}

// cycleWarnRelease gives the previous hold back, and says the warnings this
// expansion still owes. The zero value held nothing and does nothing.
type cycleWarnRelease struct {
	r    *Runner
	prev cycleWarnHold
}

// holdCycleWarnings starts counting for the expansion s, unless an enclosing
// reader of the same expansion already is: the list half of an expansion
// falls through to the scalar half, and both are one expansion.
func (r *Runner) holdCycleWarnings(s syntax.Span) cycleWarnRelease {
	// Armed whether or not the dialect has words for the warning: where it
	// has none, the count runs and every warning it says or makes up says
	// nothing (Runner.sayCycleWarning), and asking the vector here was a
	// question per expansion (#6423).
	if s.Kind != syntax.ParamExp || s.Param == nil || r.cycleWarns.e == s.Param {
		return cycleWarnRelease{}
	}
	prev := r.cycleWarns
	r.cycleWarns = cycleWarnHold{e: s.Param}
	return cycleWarnRelease{r: r, prev: prev}
}

func (h cycleWarnRelease) undo() {
	if h.r == nil {
		return
	}
	held := h.r.cycleWarns
	h.r.cycleWarns = h.prev
	if held.said != 0 {
		// A cycle was met. Where none was, nothing is owed: `${!a}` on a
		// reference names its target and warns about nothing.
		h.r.sayOwedCycleWarnings(held)
	}
}

// sayOwedCycleWarnings makes the warnings held said up to its figure. Out of
// line, so the release stays small.
func (r *Runner) sayOwedCycleWarnings(held cycleWarnHold) {
	for range cycleWarningsOf(held.e) - held.said {
		r.sayCycleWarning(held.e.Name)
	}
}

// cycleWarningCounted reports whether a warning about name is to be said,
// counting it against the expansion being held when it is about that
// expansion's own name.
func (r *Runner) cycleWarningCounted(name string) bool {
	h := &r.cycleWarns
	if h.e == nil || h.e.Name != name {
		return true
	}
	if h.said >= cycleWarningsOf(h.e) {
		return false
	}
	h.said++
	return true
}
