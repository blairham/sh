// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// listReplacement is what a list's span replacement keeps from one element to
// the next: `"${a[@]//pat/rep}"` applies one operator to every element, and
// two things about it are the same for each of them.
//
// The first is the replacement's reading, which replaceWithReading already
// kept here as a bare pointer: a pattern that reports nothing has its
// replacement read once for the whole list, measured (#5394).
//
// The second is the pattern's options. Building them is most of what a
// substitution costs before it matches anything — about forty dialect
// answers, a class scan, the extended-operator plan looked up — and on a
// list each element was building the same options again. Measured on main
// (#6423): `s=("${a[@]//((#s)[[:space:]]##|[[:space:]]##(#e))/}")` over three
// elements spent more on replacementPattern than on the matching itself.
type listReplacement struct {
	reading func(string) string
	// opts is the first element's options, kept when held says they may stand
	// for the next element's. See listReplacementPattern for when.
	opts patternOpts
	held bool
}

// listReplacementPattern is replacementPattern followed by
// recordingPatternOpts, answered from the list's first element where the
// answer cannot differ.
//
// Two things could make it differ, and the hold is refused for both:
//
//   - **The subject.** Two fields read the value as well as the pattern —
//     whether units are characters, and whether a fold reaches past ASCII —
//     and both are fixed answers for a pattern and a value that are all
//     ASCII: no character count, and a fold that is the ASCII swap. So the
//     options are kept only from an ASCII pattern and value, and reused only
//     for an ASCII value. Anything else is built afresh, exactly as before.
//   - **The shell's state between elements.** The options read the dialect's
//     answers and, for two class names, a parameter. Nothing runs between one
//     element and the next except the replacement, so the hold is taken only
//     where the replacement is inert — literal text, no expansion — and is
//     read with no question asked of the dialect. A replacement that expands
//     anything rebuilds the options per element, as it always did.
//
// A refused pattern is never kept: it ends the script at the first element,
// and the next element, if one is reached, refuses again by the usual road.
//
// A reused set gets its own bad-pattern flag. The match state it carries is
// shared on purpose: the matcher keys what it memoizes on the pattern and the
// subject and drops it when the subject changes — the reuse pathname
// expansion already makes, matching one pattern against every name in a
// directory (see matchPatternIn) — so a new element starts clean, and what
// was worked out about the pattern alone is not worked out again.
func (r *Runner) listReplacementPattern(
	pattern string, bad *bool, value string, e *syntax.ParamExpr, held *listReplacement,
) (patternOpts, bool) {
	if held != nil && held.held && isASCII(value) {
		o := held.opts
		o.bad = bad
		return o, false
	}
	o, refused := r.replacementPattern(pattern, bad, value)
	if refused {
		return o, true
	}
	o = r.recordingPatternOpts(o, pattern)
	if held != nil && holdsAcrossElements(e) && isASCII(pattern) && isASCII(value) {
		held.opts, held.held = o, true
	}
	return o, false
}

// holdsAcrossElements reports whether e's replacement is one that runs nothing
// when it is read: the word as written, with no enclosing-quote reading to
// ask the dialect about, and inert.
func holdsAcrossElements(e *syntax.ParamExpr) bool {
	return e.Arg2Enclosed == nil && e.OperandUnreadable == nil && replacementIsInert(e.Arg2)
}
