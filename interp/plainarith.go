// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// plainArithSpanShortcut switches plainArithSpan on. A variable so a test can
// run the same script with the full road answering every expansion.
var plainArithSpanShortcut = true

// plainArithSpan is the text an arithmetic expression's parameter expansion
// comes to where the read is plain, for expandArithText to place exactly as it
// places what the full road hands back.
//
// `(( ${+seen[$line]} ))`, `(( ${#list} > 1 ))`, `(( $n + 1 ))`: an
// expansion inside arithmetic is not split and not matched, so what the full
// road hands back is the value with the pathname stage's escapes taken off
// again. F-Sy-H asks `${+seen[$line]}` once per word of every git buffer it
// highlights, about sixty times a call, and each went through the whole of
// expandParam to answer whether a key is in a table (#6423).
//
// A span is admitted only where its read is one of the plain ones the rest of
// the package already makes:
//
//   - `${name[key]}` or `${name[key]-text}` of an ordinary table, which is
//     plainElementRead;
//   - `${+name[key]}` of the same, which is whether the key is there;
//   - `${#name}` of an ordinary scalar that is set, which is plainLengthOf;
//   - a bare `$name`, `${name}` or `$N` that is set, which is plainScalarRead.
//
// And the value may hold no byte of this package's marks, which the full road
// would read rather than pass through. A backslash is not among them: the
// escape the pathname stage gives it is the one taken off again, so `\`, `\\`
// and `1\*2` reach the expression as they were stored. Anything else
// goes to the full road having read nothing that matters: a read of an
// ordinary scalar or table changes nothing.
func (r *Runner) plainArithSpan(s *syntax.Span) (string, bool) {
	if !plainArithSpanShortcut || s.Kind != syntax.ParamExp || s.Param == nil ||
		!r.readsAreOnlyReads() || r.sem().GlobExpansionResults != No {
		return "", false
	}
	e := s.Param
	var v string
	var ok bool
	switch {
	case e.SetTest:
		v, ok = r.plainSetTestRead(e)
	case e.Length:
		v, ok = r.plainLengthOf(e)
	case e.Index != nil:
		v, ok = r.plainElementRead(e, false)
	case bareParamOnly(e):
		v, ok = r.plainScalarRead(e.Name)
	}
	if !ok || holdsAnOwnByte(v) {
		return "", false
	}
	r.plainArithReads++
	return v, true
}

// plainSetTestRead is `${+name[key]}` of an ordinary stored table, with the
// key read as plainElementRead reads one: `1` where the key is there and `0`
// where it is not. A produced table, an element holding a compound, and every
// name that is not a table are declined.
func (r *Runner) plainSetTestRead(e *syntax.ParamExpr) (string, bool) {
	if !plainElementShortcut || r.namespace != "" || r.frameSelected ||
		e.Index == nil || e.Op != syntax.ParamNone || e.Arg != nil {
		return "", false
	}
	bare := *e
	bare.SetTest = false
	if !plainElementShape(&bare, false) {
		return "", false
	}
	name := e.Name
	if !identifierName(name) || name == r.pipeStatusName || (r.specialNames.mayHold(name) && r.deferredParams[name]) {
		return "", false
	}
	if _, ok := r.nameref[name]; ok {
		return "", false
	}
	c := r.cell(name)
	if c == nil || c.has&slotAssoc == 0 ||
		c.has&(slotArray|slotProducer|slotArrayProducer|slotAssocProducer) != 0 {
		return "", false
	}
	key, ok := r.plainElementKey(e.Index)
	if !ok {
		return "", false
	}
	el, there := c.assoc[key]
	switch {
	case !there:
		return "0", true
	case el.Kind == ElementHoldsACompound:
		return "", false
	}
	return "1", true
}
