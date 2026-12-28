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
	// extra is what a value operator through a reference resolving outward
	// adds to the figure. See Runner.payOutwardValueOperator.
	extra int
}

// figure is how many warnings the held expansion says.
func (h *cycleWarnHold) figure() int {
	return cycleWarningsOf(h.e) + h.extra
}

// payOutwardValueOperator adds to the held figure what an operator working on
// the value says when the reference resolves outward: each such operator
// reads the shell's own cell again, and the read says the warning again.
//
// **Whether the operator has a value to work on decides it.** Measured
// 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run identical,
// counting the warnings `: "LINE"` writes from `g(){ declare -n x=y y=x;
// LINE; }; g` with the shell's own x set as the column says:
//
//	                      x=ab  x=  x=(ab 78)  x=("" "")  x=()  x=([1]=q)
//	${x:1} ${x^} ${x@Q}      3   3          2          2     1          1
//	${x#a} ${x%b}            3   1          2          1     1          1
//	${x[0]:1} ${x[0]^}       4   4          4          4     2          2
//	${x[0]#a}                4   2          4          2     2          2
//	${x[@]:1} ${x[@]#a}      3   3          3          3     2          3
//	${x:-d} ${x[0]:-d}    1, 2 in every column
//
// So against the figure of the read: an element, or the name's own value
// when the cell is a scalar, adds two, the name's value out of a list adds
// one and a whole list adds one — when there is a value: an element or
// value that is unset adds nothing, a list with no element adds nothing,
// and a pattern removal on an empty value adds nothing. Every
// substitution, case change, replacement and transform but `@a` reads it;
// a test operator does not. The same figures over `local -n x=x` and over
// the cycle through the shell's own reference, `declare -n y=x` (#7955).
func (r *Runner) payOutwardValueOperator(e *syntax.ParamExpr, value string, set bool) {
	h := &r.cycleWarns
	if h.e == nil || h.e.Name != e.Name || h.e.Op != e.Op || h.extra != 0 {
		return
	}
	if e.Op == syntax.ParamTransform && e.Transform == 'a' {
		r.payOutwardAttributeTransform(e)
		return
	}
	if !set || !readsTheValue(e) {
		return
	}
	whole := r.wholeArrayIndex(e)
	if !whole && value == "" && trimsAPattern(e.Op) {
		return
	}
	outward := e.Name
	if end, ok := r.selfReferenceTheReadReaches(e.Name); ok {
		// A read through a chain to a self reference pays what a read of
		// that self reference pays: `${z/5/six}` through `local -n z=x` to
		// `local -n x=x` is three warnings about z in bash 5.3.20 (#7987).
		outward = end
	}
	if !r.elementResolvesOutward(outward) {
		return
	}
	switch {
	case whole:
		h.extra = 1
	case e.Index != nil:
		h.extra = 2
	default:
		// The plain name reads element 0, so that is what has to be set; the
		// read answers whatever it answers (#7955 measures it beside this).
		list, zeroSet := r.shellsOwnCellShape(outward)
		switch {
		case !zeroSet:
		case list:
			h.extra = 1
		default:
			h.extra = 2
		}
	}
}

// payOutwardAttributeTransform is the `@a` case of payOutwardValueOperator:
// through a reference resolving outward, the attribute transform says one
// warning fewer than its figure over a whole subscript, and over the plain
// name when the shell's own cell is a list. Measured 2026-12-28 on bash
// 5.3.20, `-c`, five runs a row, every run identical, from `g(){ declare -n
// x=y y=x; : "LINE"; }; g`:
//
//	                x=ab  declare -i x=3  x=(ab 78)  x=()  declare -A x=([k]=ab)
//	${x@a}             3               3          2     2                     2
//	${x[0]@a}          4               4          4     4                     4
//	${x[@]@a}          3               3          3     3                     3
//
// The same over `local -n x=x`, after the pair its declaration says (#7975).
func (r *Runner) payOutwardAttributeTransform(e *syntax.ParamExpr) {
	if !r.elementResolvesOutward(e.Name) {
		return
	}
	// With no x of the shell's own the figure stands: `${x[@]@a}` is 4 there
	// and `declare x` is enough to make it 3.
	if sc := r.outermostScopeHolding(e.Name); sc == nil || !bindingNamesSomething(bindingFromScope(sc, e.Name)) {
		return
	}
	switch {
	case r.wholeArrayIndex(e):
		r.cycleWarns.extra = -1
	case e.Index == nil && r.shellsOwnCellIsAnAssignedList(e.Name):
		r.cycleWarns.extra = -1
	}
}

// shellsOwnCellIsAnAssignedList reports whether name's own cell is a list
// that was given one, even an empty one: `x=()` is, and `declare -a x` is
// not — `${x@a}` through the cycle says 2 warnings over the first and 3 over
// the second, measured beside payOutwardAttributeTransform (#7975).
func (r *Runner) shellsOwnCellIsAnAssignedList(name string) bool {
	defer r.liftWhereOutward(name)()
	return r.nameIsAList(name) && !r.attrHas(name, attrDeclaredOnlyCompound)
}

// readsTheValue reports whether e's operator works on the value it read,
// rather than testing it. See Runner.payOutwardValueOperator.
func readsTheValue(e *syntax.ParamExpr) bool {
	switch e.Op {
	case syntax.ParamTrimPrefix, syntax.ParamTrimPrefixLong, syntax.ParamTrimSuffix,
		syntax.ParamTrimSuffixLong, syntax.ParamReplace, syntax.ParamSubstring,
		syntax.ParamUpperFirst, syntax.ParamLowerFirst, syntax.ParamToggleFirst,
		syntax.ParamToggle, syntax.ParamUpper, syntax.ParamLower:
		return true
	case syntax.ParamTransform:
		return e.Transform != 'a'
	}
	return false
}

// trimsAPattern reports whether op removes a pattern, the one kind of
// operator that does not read an empty value.
func trimsAPattern(op syntax.ParamOp) bool {
	switch op {
	case syntax.ParamTrimPrefix, syntax.ParamTrimPrefixLong, syntax.ParamTrimSuffix, syntax.ParamTrimSuffixLong:
		return true
	}
	return false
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
	for range held.figure() - held.said {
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
	if h.said >= h.figure() {
		return false
	}
	h.said++
	return true
}
