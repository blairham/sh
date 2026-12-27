// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// plainElementShortcut switches plainElementRead on. A test turns it off to
// run the same script down the full road and compare (#6423).
var plainElementShortcut = true

// plainElementRead is the text of `${name[key]}` or `${name[key]-word}` where
// the table is an ordinary association, or a produced one whose one-key
// reading is marked pure, and the key is plain literal text or a bare
// parameter. It answers what the full road (readArraySubscript and the
// operator after it) answers for those shapes, and declines everything else
// so the full road answers it instead.
//
// It exists because a syntax highlighter reads table elements by the
// hundred per keystroke — `${functions[$name]}`, `${styles[key]-}` — and the
// full road costs about twice what the reference shell spends on one. The
// split and quoted callers apply their own alphabet to what comes back; this
// is only the read.
//
// What it declines, and why:
//   - a `:-` operator or any other one: an empty element and an unset one
//     part there, and the full road owns that distinction;
//   - an absent key with no operator: `set -u` refuses it, and the refusal's
//     wording is the full road's;
//   - a namespace or a selected frame: the cell is not the one r.cell names;
//   - a reference, a deferred special, `$pipestatus`: each answers through
//     code of its own;
//   - an indexed array or a scalar producer: the subscript is arithmetic;
//   - an element holding a compound value: its text is assembled elsewhere;
//   - a produced table not marked pure: a declined read goes on to the full
//     road, which reads again, and a second read of something with an
//     effect is an effect the shell has once.
func (r *Runner) plainElementRead(e *syntax.ParamExpr, inSubscript bool) (string, bool) {
	if !plainElementShortcut || e == nil || r.namespace != "" || r.frameSelected || !plainElementShape(e, inSubscript) {
		return "", false
	}
	var deflt string
	switch e.Op {
	case syntax.ParamNone:
		if e.Arg != nil {
			return "", false
		}
	case syntax.ParamDefault:
		if e.Colon {
			return "", false
		}
		t, ok := plainDefaultText(e.Arg)
		if !ok {
			return "", false
		}
		deflt = t
	default:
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
	if c == nil || c.has&(slotArray|slotProducer|slotArrayProducer) != 0 {
		return "", false
	}
	key, ok := r.plainElementKey(e.Index)
	if !ok {
		return "", false
	}
	switch {
	case c.has&slotAssoc != 0:
		if c.has&slotAssocProducer != 0 {
			return "", false
		}
		el, ok := c.assoc[key]
		if !ok {
			if e.Op == syntax.ParamDefault {
				return deflt, true
			}
			return "", false
		}
		if el.Kind == ElementHoldsACompound {
			return "", false
		}
		return el.scalar(), true
	case c.has&slotAssocProducer != 0:
		produce, keyed := r.dynamicAssocElements[name]
		if !keyed || !r.dynamicAssocElementsPure[name] {
			return "", false
		}
		// An absent key comes back declined whatever the operator, so the
		// full road decides what a produced table's missing key means.
		return produce(r, key)
	}
	return "", false
}

// plainDefaultText is the text of a `-` operator's word where that word is
// empty or one unquoted run of plain field bytes, which is the whole of what
// the full road would make of it: no expansion, no quote removal, no split.
func plainDefaultText(w *syntax.Word) (string, bool) {
	if w == nil || len(w.Spans) == 0 {
		return "", true
	}
	if len(w.Spans) != 1 {
		return "", false
	}
	s := &w.Spans[0]
	if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted {
		return "", false
	}
	if s.Value == "" {
		return "", true
	}
	if !plainField(s.Value) || s.Value == "[" {
		return "", false
	}
	return s.Value, true
}

// plainElementKey is the key a plain subscript names: unquoted literal text of
// plainKeyText's bytes, or a bare parameter read through plainKeyValue. An
// empty key, `@` and `*` are declined, since each is a different read (an
// empty key's refusal is dialect-worded, and the other two are the whole
// table).
func (r *Runner) plainElementKey(w *syntax.Word) (string, bool) {
	if w == nil || len(w.Spans) != 1 {
		return "", false
	}
	s := &w.Spans[0]
	switch s.Kind {
	case syntax.Literal:
		if s.Quoting != syntax.Unquoted || !plainKeyText(s.Value) {
			return "", false
		}
		return s.Value, true
	case syntax.ParamExp:
		if s.Quoting != syntax.Unquoted {
			return "", false
		}
		v, ok := r.plainKeyValue(w)
		if !ok || v == "" || v == "@" || v == "*" {
			return "", false
		}
		return v, true
	}
	return "", false
}

// plainKeyText reports whether a literal key is made only of bytes a
// subscript passes through untouched: letters, digits and `_-.:/+`. Nothing
// there is a quote, a pattern character, a tilde or an expansion.
func plainKeyText(s string) bool {
	if s == "" || s == "@" || s == "*" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '_', c == '-', c == '.', c == ':', c == '/', c == '+':
		default:
			return false
		}
	}
	return true
}

// plainElementShape is bareShapeIn with a plain subscript admitted: an index
// and at most an operator, and none of the flags, modifiers or slices that
// each have code of their own on the full road.
func plainElementShape(e *syntax.ParamExpr, inSubscript bool) bool {
	if e.Index == nil || e.BareIndexText != nil || e.BareIndexUnclosed ||
		e.Length || e.Indirect || e.Prefix != 0 || e.Member != "" || e.Inner != nil ||
		e.Arg2 != nil || e.OperandUnreadable != nil ||
		e.RawTail != "" || e.Transform != 0 || e.HasFlags || e.QuoteModifier != 0 ||
		e.IndexFlags != nil || e.IndexRange != nil || e.IndexDots != nil || len(e.Leading) > 0 ||
		e.TildeFlags != 0 || e.SplitFlags != 0 || e.RcExpandFlags != 0 || e.SetTest ||
		e.Bad || e.BadTransform || e.RefusedAtExpansion != nil || (e.InsideASubscript && !inSubscript) {
		return false
	}
	return true
}
