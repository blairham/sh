// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// plainKeyShortcut switches the read below on. It is a variable so a test can
// run the same script with every key read by the full road and require the
// same answers.
var plainKeyShortcut = true

// plainKeyValue is the key a subscript of one bare `$name` comes to, where
// the name is an ordinary scalar holding plain text: that text, read once.
//
// assocKeyIn reads a key two ways and compares them — expanded with its
// quotes removed, and rendered as written — and asks the dialect which to
// take only where the two differ. For a subscript that is one unquoted bare
// `$name`, both are the variable's value. The expansion reads it through the
// word loop, and the rendering reads it again through expandParam, because
// the expansion's mark of standing inside a subscript kept it off the plain
// read (#6423). F-Sy-H reads its state tables this way, `$_fsh_state[$name]`
// and the like, a few dozen times a highlight call.
//
// What the full road does around the two reads does nothing for such a
// word, so it is left out with them:
//
//   - the quoted-text wording is for a refusal, and a plain read refuses
//     nothing;
//   - the leading tilde is a literal `~`, and the word opens with a `$`;
//   - the substitution hold is for a `$(…)` in the subscript, and there is
//     none;
//   - a failed expansion cannot happen on an ordinary scalar that is set.
//
// plainParamValueIn settles everything else before it reads: the name is an
// identifier or a positional parameter, not a reference, a produced
// parameter, an array or a watched name; it is set; and its value is plain
// text with no bracket. A word it declines goes to the full road having read
// nothing.
//
// The same holds for a key written as plain text, and for one that joins
// plain text and such names, `chroma-${name}-call-nr` and the like: an
// unquoted literal holding only plainKeyText's bytes is that text under both
// readings, and the rendering otherwise read each name a
// second time. F-Sy-H keys its state table that way about a hundred and
// seventy times a highlight call, most of them plain text (#6423).
func (r *Runner) plainKeyValue(w *syntax.Word) (string, bool) {
	if !plainKeyShortcut || w == nil || len(w.Spans) == 0 || !r.readsAreOnlyReads() {
		return "", false
	}
	if len(w.Spans) == 1 {
		if v, ok := plainKeyLiteral(&w.Spans[0]); ok {
			r.plainKeyReads++
			return v, true
		}
		v, ok := r.plainParamSpan(&w.Spans[0], true)
		if !ok {
			return "", false
		}
		r.plainKeyReads++
		return v, true
	}
	// On the stack for the few spans a key has.
	var buf [64]byte
	key := buf[:0]
	for i := range w.Spans {
		s := &w.Spans[i]
		v, ok := plainKeyLiteral(s)
		if !ok {
			if v, ok = r.plainParamSpan(s, true); !ok {
				return "", false
			}
		}
		key = append(key, v...)
	}
	r.plainKeyReads++
	return string(key), true
}

// plainKeyLiteral is the text of a key's unquoted literal span where both of
// assocKeyIn's readings are that text: plainKeyText's bytes, so no quote,
// backslash, tilde, bracket or mark of the expander's.
func plainKeyLiteral(s *syntax.Span) (string, bool) {
	if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted || !plainKeyText(s.Value) {
		return "", false
	}
	return s.Value, true
}
