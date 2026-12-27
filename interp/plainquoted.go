// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// A word that is one pair of double quotes around plain text and bare reads.
//
// `"$line"`, `"$a $b"`, `x="$1"`: inside double quotes nothing is split,
// nothing is matched against the filesystem and no tilde is read, so what
// such a word comes to is its text with each read replaced by the value. The
// full road gets there all the same — it escapes every value for the pathname
// stage, takes the escapes back off, and walks the word through the span loop
// — and that was most of what these words cost. F-Sy-H's highlighter writes
// them everywhere: `reply+=( "$line" )` over a list of subcommands, `[[ "$x"
// == … ]]`, `local w="$3"`, about two hundred a call on a git buffer (#6423).
//
// A span is admitted only where the full road's answer is the text itself:
//
//   - double-quoted literal text holding no backslash, `$` or backquote, which
//     are the three characters a double quotation still reads;
//   - a double-quoted bare `$name`, `${name}` or `$N` of an ordinary scalar or
//     a positional parameter that is set — the read plainParamSpan makes,
//     without its alphabet, which is about a word that is split and matched.
//
// And neither may hold a NUL or the lead byte of the marks this package writes
// into text (U+FDE8 and its neighbors, and the NUL that stands for a value's
// backslash): those are the bytes the full road treats as its own, so a value
// carrying one is left to it. An unset name goes to the full road too, which
// is where `set -u` is answered.
//
// Anything else sends the whole word to the full road having read nothing
// that matters, the arrangement plainParamValue already rests on: a read of an
// ordinary scalar changes nothing. TestAPlainQuotedWordAnswersAsTheFullRoadDoes
// runs scripts over each shape and its neighbors with the route on and off and
// requires the same output.

// plainQuotedShortcut switches plainQuotedValue on. A variable so a test can
// run the same script with the full road answering every word.
var plainQuotedShortcut = true

// plainQuotedValue is the text of a word whose every span is one of the two
// shapes above.
func (r *Runner) plainQuotedValue(w *syntax.Word) (string, bool) {
	if !plainQuotedShortcut || w == nil || len(w.Spans) == 0 || !r.readsAreOnlyReads() {
		return "", false
	}
	if len(w.Spans) == 1 {
		return r.plainQuotedSpan(&w.Spans[0])
	}
	var b strings.Builder
	for i := range w.Spans {
		t, ok := r.plainQuotedSpan(&w.Spans[i])
		if !ok {
			return "", false
		}
		b.WriteString(t)
	}
	return b.String(), true
}

// plainQuotedSpan is one span's text, where it is one plainQuotedValue admits.
func (r *Runner) plainQuotedSpan(s *syntax.Span) (string, bool) {
	if s.Quoting != syntax.DoubleQuoted {
		return "", false
	}
	switch s.Kind {
	case syntax.Literal:
		if strings.ContainsAny(s.Value, "\\$`") || holdsAnOwnByte(s.Value) {
			return "", false
		}
		return s.Value, true
	case syntax.ParamExp:
		var v string
		var ok bool
		switch {
		case !plainParamShortcut:
			return "", false
		case s.Param != nil && s.Param.Index != nil:
			v, ok = r.plainElementRead(s.Param, false)
		case bareParamOnly(s.Param):
			v, ok = r.plainScalarRead(s.Param.Name)
		}
		if !ok || holdsAnOwnByte(v) {
			return "", false
		}
		return v, true
	}
	return "", false
}

// plainUnsplitParamValue is the value of a word that is one unquoted bare read
// of an ordinary scalar or positional parameter that is set, for a caller that
// neither splits the word nor matches it: a condition's operand, read through
// markedSubscriptWord. With no splitting, an unquoted read differs from a
// quoted one only where the dialect takes an expansion's result as a pattern
// (Semantics.GlobExpansionResults, zsh's `globsubst`), so the route is taken
// only where it does not, and the value is then its own text — whatever its
// characters, which is what plainParamValue's alphabet cannot say about a word
// that might be split (#6423).
func (r *Runner) plainUnsplitParamValue(w *syntax.Word) (string, bool) {
	if !plainQuotedShortcut || w == nil || len(w.Spans) != 1 || !r.readsAreOnlyReads() ||
		r.sem().GlobExpansionResults != No {
		return "", false
	}
	s := &w.Spans[0]
	if s.Kind != syntax.ParamExp || s.Quoting != syntax.Unquoted || !plainParamShortcut {
		return "", false
	}
	var v string
	var ok bool
	switch {
	case s.Param != nil && s.Param.Index != nil:
		v, ok = r.plainElementRead(s.Param, false)
	case bareParamOnly(s.Param):
		v, ok = r.plainScalarRead(s.Param.Name)
	}
	if !ok || holdsAnOwnByte(v) {
		return "", false
	}
	return v, true
}

// plainScalarRead is the value of a positional parameter or an ordinary
// scalar that is set, read the way plainParamSpan reads one; anything else is
// not answered.
func (r *Runner) plainScalarRead(name string) (string, bool) {
	if n, ok := positionalNumber(name); ok {
		p := r.params()
		if n > len(p) {
			return "", false
		}
		return p[n-1], true
	}
	if !identifierName(name) || !r.ordinaryScalarName(name) {
		return "", false
	}
	return r.getVar(name)
}

// holdsAnOwnByte reports whether s holds a byte the expansion roads read as
// one of their own marks: the NUL that stands for a value's backslash, and
// the lead byte of the marks in the U+FDE8–U+FDEF block.
func holdsAnOwnByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c == 0 || c == 0xef {
			return true
		}
	}
	return false
}
