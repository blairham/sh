// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"unicode/utf8"

	"github.com/blairham/sh/syntax"
)

// plainQuotedPatternShortcut switches plainQuotedPattern on. A variable so a
// test can run the same script with every pattern operand built and matched.
var plainQuotedPatternShortcut = true

// plainQuotedPattern is the text of a condition's pattern operand that is a
// literal: a word plainQuotedValue reads, all double-quoted plain text and
// reads, so that every character of it reaches the matcher escaped and the
// match is the two strings being equal.
//
// `[[ ${functions[$name]-} == "${saved[$name]-}" ]]`: F-Sy-H compares each
// function it manages with the copy it saved, forty times a highlight call,
// and each built the whole body into a pattern with every metacharacter
// escaped and then handed it to the matcher, to learn whether two strings
// were the same (#6423).
//
// What it declines, beyond what plainQuotedValue does:
//
//   - a run-time option folding case, under which equal is not the question;
//   - a value that is not whole characters, where whether the units are
//     characters is the matcher's to say (see plainPatternMatch, which draws
//     the same line for the same reason);
//   - a value holding a backslash, whose escape the full road writes and the
//     matcher then reads by the dialect's PatternEscapeReaches: in a vector
//     that escapes only some characters, the two parted on `a\b`.
//
// plainQuotedMatch answers the pattern test x of left where its right operand
// is one plainQuotedPattern reads: the two strings being equal, or for `!=`
// their being different. Never where a trace line is being written, since the
// line shows the pattern the matcher is handed.
func (r *Runner) plainQuotedMatch(x *syntax.CondBinary, left string) (matched, ok bool) {
	if r.conditionPrimaryWritten() {
		return false, false
	}
	v, ok := r.plainQuotedPattern(x.Y)
	if !ok {
		return false, false
	}
	return (left == v) != (x.Op == "!="), true
}

// plainQuotedPattern is the literal plainQuotedMatch compares with.
func (r *Runner) plainQuotedPattern(w *syntax.Word) (string, bool) {
	if !plainQuotedPatternShortcut || r.MatchOption(MatchFoldsCase) {
		return "", false
	}
	v, ok := r.plainQuotedValue(w)
	if !ok || !utf8.ValidString(v) || hasByte(v, '\\') {
		return "", false
	}
	r.plainQuotedPatterns++
	return v, true
}
