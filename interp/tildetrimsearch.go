// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// A trim whose pattern opens with a `~(…)` group of a flavor that searches —
// every flavor but the glob — removes a matched span wherever it sits rather
// than a prefix or a suffix (#7516). The flavors' own matching is a substring
// search, and a trim keeps it: the four operators stop being anchored at
// either end and choose among the matches by where they begin.
//
// Measured 2026-12-02 on ksh93u+ 2012-08-01, `-c`:
//
//	v=xaay;     ${v#~(E)a+}           xay      the first start, the shortest
//	v=xaay;     ${v##~(E)a+}          xy       the first start, the longest
//	v=abcabc;   ${v#~(E)b.*}          acabc
//	v=abcabc;   ${v##~(E)b.*}         a
//	v=abcd;     ${v%~(E)(bcd|c)}      abd      the **last** start, so `c`
//	                                           and not the `bcd` ending last
//	v=xabbz;    ${v%~(E)ab*}          xz       and the longest there
//	v=abcd;     ${v%%~(E)(bcd|c)}     a        the **first** start, longest:
//	v=xaayaaaz; ${v%%~(E)a+}          xyaaaz   the same answer as `##`
//	v=abc;      ${v%~(E)b*}           abc      an empty match takes nothing,
//	                                           and so with `#`, `##` and `%%`
//	v=abcabc;   ${v%~(E)ab$}          abcabc   an anchor is the subject's
//	v=xaay;     ${v##~(K)a}           xaay     (control) the glob stays put
//
// The same rows hold with `G`, `X`, `P`, `F`, `L` and `V` in place of `E`,
// and with `i` beside it. So the walk is the one a searching trim already
// takes — see searchflag.go — with `%` read as the longest at the last start
// and `%%` as the longest at the first, which is `##`.

// tildeAnchorsOnThePiece reads the anchors of a searching flavor's expression
// against the subject rather than against the piece, which may sit anywhere in
// it: `^` holds only for a piece at the start and `$` only for one at the end.
// It hands back the expression to match the piece with, or false where the
// piece cannot match at all.
//
// A basic expression anchors only at its very ends, so a piece the anchor
// cannot hold on is refused outright. An extended one anchors wherever a bare
// `^` or `$` stands — an arm of an alternation can carry its own — so each
// one that cannot hold is rewritten into an expression that matches nothing,
// and the arms without one still match. A literal has no anchors.
//
// Measured 2026-12-02 on ksh93u+ 2012-08-01, `-c`:
//
//	v=abcabc; ${v%~(E)ab$}      abcabc
//	v=abcabc; ${v#~(E)^b}       abcabc
//	v=abc;    ${v%~(E)c$}       ab
//	v=xb;     ${v##~(E)^a|b}    x        the arm without the anchor
//	v=xbx;    ${v#~(E)^a|b}     xx
//	v=abab;   ${v%~(G)b$}       aba
//	v=a^b;    ${v#~(F)^b}       a        a literal's `^` is a character
func tildeAnchorsOnThePiece(m tildeModifier, pattern, piece, subject string, base int) (string, bool) {
	atStart, atEnd := base == 0, base+len(piece) == len(subject)
	switch m.flavor {
	case tildeBRE:
		if strings.HasPrefix(pattern, "^") && !atStart {
			return pattern, false
		}
		if strings.HasSuffix(pattern, "$") && !strings.HasSuffix(pattern, `\$`) && !atEnd {
			return pattern, false
		}
	case tildeERE, tildeAugERE, tildePerl:
		if !atStart || !atEnd {
			return unholdableAnchorsRefused(pattern, atStart, atEnd), true
		}
	}
	return pattern, true
}

// neverMatches is an expression no position satisfies: a word boundary that
// is not one.
const neverMatches = `(?:\b\B)`

// unholdableAnchorsRefused rewrites each bare `^` of an extended expression
// into neverMatches unless the piece starts the subject, and each bare `$`
// unless it ends it. A backslash-escaped character and a bracket expression
// are passed over whole.
func unholdableAnchorsRefused(pattern string, atStart, atEnd bool) string {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '\\' && i+1 < len(pattern):
			b.WriteString(pattern[i : i+2])
			i++
		case c == '[':
			j := bracketExpressionEnd(pattern, i)
			b.WriteString(pattern[i:j])
			i = j - 1
		case c == '^' && !atStart, c == '$' && !atEnd:
			b.WriteString(neverMatches)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// bracketExpressionEnd is the index just past the bracket expression opening
// at i: a `]` first, or first after `^`, is a member, and so is everything in
// a `[:…:]`, `[=…=]` or `[.….]`. An unclosed one runs to the end.
func bracketExpressionEnd(p string, i int) int {
	j := i + 1
	if j < len(p) && p[j] == '^' {
		j++
	}
	if j < len(p) && p[j] == ']' {
		j++
	}
	for j < len(p) {
		switch {
		case p[j] == '[' && j+1 < len(p) && strings.IndexByte(":=.", p[j+1]) >= 0:
			if k := strings.Index(p[j+2:], string(p[j+1])+"]"); k >= 0 {
				j += 2 + k + 2
				continue
			}
			j++
		case p[j] == ']':
			return j + 1
		default:
			j++
		}
	}
	return len(p)
}

// tildeFlavorSearches reports whether a trim's pattern opens with a group of a
// flavor that searches, which turns the trim into a span removal.
func tildeFlavorSearches(pattern string, o patternOpts) bool {
	m, ok := tildePrefixModifier(pattern, o.tilde)
	return ok && m.flavor != tildeGlob && m.flavor != tildeNever
}

// tildeSearchingTrimOp is the searching operator a trim under a searching
// flavor is walked as: `%` takes the longest match at the last start and `%%`
// the longest at the first, where the search flag reads them as the shortest
// and the longest at the last.
func tildeSearchingTrimOp(op syntax.ParamOp) syntax.ParamOp {
	switch op {
	case syntax.ParamTrimSuffix:
		return syntax.ParamTrimSuffixLong
	case syntax.ParamTrimSuffixLong:
		return syntax.ParamTrimPrefixLong
	}
	return op
}
