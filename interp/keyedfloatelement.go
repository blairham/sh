// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"fmt"
	"math"
	"strconv"
)

// keyedFloatElementListed is the text a listing writes for an element a
// keyed write is about to leave in a float table, and empty where the
// listing writes what the element holds.
//
// An element **the table gains after its letter** carries a precision of its
// own, and that precision is 0. A read does not see it: `${m[a]}` is written
// at the name's precision. A listing does, and writes the element the way
// `printf %.0f` does, or `%.0g` for the `E` letter. Measured 2026-12-25 on
// ksh93u+ 2012-08-01, `-c`, after `typeset -F2 -A m`:
//
//	m[a]=1.256; typeset -p m            ([a]=1)        ${m[a]} 1.26
//	typeset m[a]=1.256; typeset -p m    ([a]=1)
//	m+=([a]=1.256); typeset -p m        ([a]=1)
//	(( m[a]=1.256 )); typeset -p m      ([a]=1)
//	m[a]=1.256 :; typeset -p m          ([a]=1)
//	typeset -p 'm[a]'                   typeset -F 0 m[a]=1
//
// and `typeset -E3 -A e; e[a]=1234.5` lists `([a]=1e+03)`. The last row is
// the element saying what it carries in as many words.
//
// What decides is **whether the element was standing when the letter
// arrived**, not the route that wrote it. Holding the literal fixed,
// `typeset -A m=([a]=1.256); typeset -F2 m` lists `([a]=1.26)`, and so does
// `typeset -F2 -A m=([a]=1.256)`, where the letter arrives over what the
// declaration's own literal placed; `typeset -F2 -A m; typeset -A
// m=([a]=1.256)` lists `([a]=1)`, the letter having been there first. And an
// element keeps what it was given when it is written again: `typeset -F2 -A
// m=([a]=1); m[a]=2.567` lists `([a]=2.57)`, where `m[a]=1.256; m[a]=3.456`
// lists `([a]=3)`. So a key the table holds without a precision of its own
// keeps none, a key holding one keeps it, and a new key takes one.
//
// The integer letter has no such split — `typeset -Ai m; m[a]=1+1` lists
// `([a]=2)` — and neither has an indexed float array: `typeset -F2 -a m;
// m[1]=1.256` lists `([1]=1.26)`. So this is asked only of a float table.
// See Semantics.KeyedFloatElementIsListedAtPrecisionZero (#7668).
//
// The bool is false where the axis went unanswered, and the store stops.
func (r *Runner) keyedFloatElementListed(name, key, value string, kind ElementKind) (string, bool) {
	if kind != ElementHoldsItsValue {
		return "", true
	}
	if _, float := r.floatPrecision[name]; !float || r.floatLetterByThisLine[name] {
		// No letter, or a letter this very declaration is bringing: what
		// its literal places is standing when the letter arrives.
		return "", true
	}
	if prev, had := r.assocsAt(name)[key]; had && prev.listed == "" {
		// Standing when the letter arrived, or written before the table
		// carried one: the name's precision, which is Str.
		return "", true
	}
	// The number the fold just wrote, every digit of it: the rendering at
	// the name's precision has already rounded once, and rounding it again
	// at 0 places would round twice — 1.496 is `1.50` there and so `2`,
	// where the reference lists `1`.
	v, ok := r.storedFloatValue(name, value)
	if !ok {
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "", true
		}
		v = f
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		// Named rather than written at any precision. See
		// floatIsNamedRatherThanWritten.
		return "", true
	}
	// A refusal already on the record is somebody else's and stops nothing
	// here; only one this asks for does. See setAssocElemAs.
	was := r.unspecified
	if !r.ask(r.sem().KeyedFloatElementIsListedAtPrecisionZero,
		"an element a float table gains being listed at a precision of 0") {
		return "", was || !r.unspecified
	}
	// printf's own layout, and its own half rule, because that is the
	// reference's rendering of the element: `printf %.0f 2.5` is `3` there
	// and so is the listing. Laid out by the one renderer printf uses, so
	// the two cannot disagree about a half.
	spec, verb := "%.0", byte('f')
	if r.floatIsExponent(name) {
		verb = 'g'
	}
	v = r.printfFloatTie(spec, verb, v)
	if r.unspecified && !was {
		return "", false
	}
	return fmt.Sprintf(spec+string(verb), v), true
}

// noteAFloatLetterArriving records that the declaration running now has
// just given name a float letter it did not carry. The operand's literal is
// stored after the builtin returns, by assignOperands, so the record lives as
// long as Runner.containerByThisLinesLetter does: one simple command.
func (r *Runner) noteAFloatLetterArriving(name string, floatBefore bool) {
	if _, float := r.floatPrecision[name]; !float || floatBefore {
		return
	}
	if r.floatLetterByThisLine == nil {
		r.floatLetterByThisLine = map[string]bool{}
	}
	r.floatLetterByThisLine[name] = true
}
