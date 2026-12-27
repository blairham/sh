// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// A subscript's own flag group — `${a[(re)value]}` — selects an element by
// *searching* rather than by counting. One grammar in the panel has it
// (syntax.Dialect.ArraySubscriptFlags), so what the letters mean here is that
// shell's answer, measured with the binary and recorded in
// docs/spec/grammar/parameter-expansion.md.
//
// Four letters do the selecting and they are mutually exclusive — the last
// one written wins, measured: `(ri)` is an index and `(ir)` an element:
//
//	(r)  the first element the operand matches, or nothing
//	(R)  the last such element
//	(i)  the index of the first match, or one past the last element
//	(I)  the index of the last match, or one before the first
//
// and three modify the search: `(e)` makes the operand a literal string
// rather than a pattern, `(n:expr:)` asks for the expr'th match rather than
// the first, and `(b:expr:)` moves where the search starts.
//
// That is the reading over an *ordered* array. Over an association the same
// four letters are a different construct — see searchAssoc, where the case of
// the letter is how many matches come back rather than which end the search
// started from, and two of the three modifiers are ignored.
//
// A group with *no* selecting letter changes nothing about the reading:
// `${a[()2]}` and `${a[(e)2]}` are both the second element, measured. That is
// why this reports whether it handled the subscript rather than answering
// every flagged one — the ordinary reading is still the right one for a group
// that only says how a search it did not ask for would have run.

// implementedSubscriptFlags are the letters this carries. The other six the
// grammar accepts are refused *by name* when the subscript is reached, for
// the reason implementedParamFlags gives: the only thing worse than refusing
// a flag is answering it wrong at status 0, and a subscript flag's wrong
// answer is a plausible element rather than a visible failure.
const implementedSubscriptFlags = "rRiIenbkKfwps"

// searchSubscriptFlags are the six that select. Written in no particular
// order; only which of them came last matters.
const searchSubscriptFlags = "rRiIkK"

// orderedSearchLetter is the letter an *ordered* search runs under, which is
// where `k` and `K` are `r` and `R` under another spelling.
//
// Measured on zsh 5.9.2, 2026-09-12, and unanimous over every surface a
// search reaches:
//
//	a=(x y z x); ${a[(k)x]} ${a[(r)x]}     x   x     the same match
//	a=(x y z x); ${a[(K)*]} ${a[(R)*]}     x   x     the same direction
//	a=(x y z);   ${a[(k)q]} ${a[(r)q]}     ``  ``    the same miss
//	a=(p q p);   ${a[(kn:2:)p]}            p         the same modifiers
//	a=(p q r);   a[(k)q]=Z                 p Z r     the same element written
//	a=(p q r);   unset 'a[(k)q]'           p   r     and the same one removed
//	a=(p q r s); ${a[(k)q,3]}              q r       the same end of a range
//	s=hello;     ${s[(k)l]}                l         and the same character
//
// So on everything but a table the pair is the pair above wearing two more
// letters, and normalizing here is what keeps the direction from being
// answered in one of the three places that ask it and not the others —
// searchIndex, searchElements and scalarSearchIndex each test for a backward
// walk on their own.
//
// A **table** is where they part and is not normalized: `k` looks a key up
// exactly, with no pattern and no walk, so `${m[(k)aa]}` is the value under
// `aa` where `${m[(r)aa]}` searches the values and finds nothing. See
// searchAssoc, which is the one caller that keeps the letter (#1986).
func orderedSearchLetter(search byte) byte {
	switch search {
	case 'k':
		return 'r'
	case 'K':
		return 'R'
	}
	return search
}

// flaggedSubscript answers a subscript that carries a flag group, reporting
// whether it answered at all.
func (r *Runner) flaggedSubscript(e *syntax.ParamExpr) ([]string, bool) {
	search, ok := r.subscriptSearch(e)
	if !ok {
		return nil, true
	}
	// `(f)` says what the units *are* where every other letter says how a
	// search over them runs, so it has something to answer with when nothing
	// selects. See interp/linesubscript.go.
	lines := subscriptCountsLines(e.IndexFlags)
	if search == 0 && !lines {
		// Nothing to select by, so the operand is an ordinary subscript.
		return nil, false
	}
	if keys, ok := r.keySearchWithoutValues(e, search); ok {
		return keys, true
	}
	if a, isAssoc := r.assocFor(e.Name); isAssoc {
		if search == 0 {
			// A table has no lines for `(f)` to count — measured,
			// `${m[(f)k1]}` is `${m[k1]}` — so the group says nothing and
			// the key reading is left to answer.
			return nil, false
		}
		return r.searchAssoc(e, a, e.IndexFlags, search), true
	}
	elems, scalar, held := r.subscriptTarget(e)
	if !held {
		// A name holding nothing is searched and found to hold nothing:
		// measured, `${nosucharray[(i)x]}` is empty rather than the
		// one-past-the-end an *empty* array answers with.
		return nil, true
	}
	if lines && scalar {
		return r.lineSubscript(e, orderedSearchLetter(search), elems[0])
	}
	if search == 0 {
		// An array counts its elements whatever the group says, so `(f)`
		// over one is the ordinary reading: measured, `${a[(f)9]}` on three
		// elements is empty where a string's `${v[(f)9]}` is its last line.
		return nil, false
	}
	return r.searchSubscript(e, orderedSearchLetter(search),
		subscriptSource{name: e.Name, elems: elems, scalar: scalar})
}

// subscriptSearch reads the flag group and says which letter selects, having
// refused by name any letter this does not carry.
//
// A zero letter with ok is a group that says only how a search it never asked
// for would have run — `${a[(e)2]}` is the second element — and its caller
// falls back to the ordinary reading.
func (r *Runner) subscriptSearch(e *syntax.ParamExpr) (search byte, ok bool) {
	g := e.IndexFlags
	for _, c := range g.Flags {
		if !strings.ContainsRune(implementedSubscriptFlags, c) {
			r.refuseSubscriptFlag(e, string(c), "")
			return 0, false
		}
	}
	return lastOf(g.Flags, searchSubscriptFlags), true
}

// searchSubscript answers a search subscript against values already in hand,
// so that a name's elements and an expansion's result are searched by the
// same code. See subscriptSource.
//
// All four letters name the same position and part company only over what
// they substitute: `i` and `I` the index itself, `r` and `R` the value that
// index reads. So this is searchIndex plus one lookup, and the two misses
// need no case of their own — both land outside the values and read as
// nothing, which is what `${a[(r)zz]}` and `${s[(R)zz]}` already were.
func (r *Runner) searchSubscript(e *syntax.ParamExpr, search byte, src subscriptSource) ([]string, bool) {
	at := r.searchIndex(e.IndexFlags, search, src)
	if search == 'i' || search == 'I' || r.subscriptIsReadAsItsIndex(e, src) {
		return []string{itoa(at)}, true
	}
	if at == 0 && r.zeroSubscriptIsTheFirst() {
		// The miss going back is the index 0, which names the first element
		// where a subscript of 0 does. Measured on zsh 5.9.2 with
		// `ksh_zero_subscript` on and `a=(p q r)`: `$a[(R)nf]` is `p`,
		// `s=hello; $s[(R)z]` is `h`, while `$a[(I)nf]` is still 0.
		at = 1
	}
	units := src.elems
	if src.scalar {
		units = r.units(src.elems[0])
	}
	if pos := at - r.arrayBase(); pos >= 0 && pos < len(units) {
		return []string{units[pos]}, true
	} else if pos < 0 && !src.scalar {
		// A backward miss names the place before the first element. See
		// Runner.subscriptBeforeTheFirst.
		r.subscriptBeforeTheFirst = true
	}
	return nil, true
}

// searchIndex is the position a search subscript names, in the dialect's own
// base and whether or not anything matched.
//
// The index is the base plus the element's *position*, which is the same
// thing only while an array has no gaps. It has none in the grammar that has
// this construct — measured, `a=(x); a[5]=y` there leaves five elements and
// `${a[(i)y]}` is 5 — and a grammar that kept its gaps would need the stored
// subscript rather than the position. Written down here because nothing in
// this file would notice the difference.
//
// Three misses, and which one a letter takes is the whole of the difference
// between the pairs: one past the last element going forward, one before the
// first going back, and one before the first either way where the walk began
// below the array (see searchElements). `r` takes the forward miss and `R`
// the backward one, which is what makes `a[(r)new]=v` an append and
// `${a[(R)zz,-1]}` the whole array.
func (r *Runner) searchIndex(g *syntax.SubscriptFlags, search byte, src subscriptSource) int {
	if src.scalar {
		return r.scalarSearchIndex(g, search, r.units(src.elems[0]), src.elems[0])
	}
	elems := src.elems
	if src.ghosts {
		// A ghost is one character to a search, though the element it names
		// is still empty. Measured on zsh 5.9.2 under `LC_ALL=C` with
		// `b=(xyz "" y)`: `"${${b[@]}[(i)?]}"` and `"${${b[@]}[(i)[^x]]}"`
		// are 2, `"${${b[@]}[(i)]}"` is 4 and `"${${b[@]}[(I)]}"` is 0 —
		// nothing is empty to the empty pattern — and `"${${b[@]}[(r)?]}"`
		// is the empty element (#5412).
		elems = ghostsAsOneUnit(elems)
	}
	at, found, miss := r.searchElements(g, search, elems)
	base := r.arrayBase()
	switch {
	case found:
		return base + at
	case miss == missBelow || search == 'R' || search == 'I':
		return base - 1
	default:
		return base + len(src.elems)
	}
}

// missKind is which of the three ways a search came to nothing, which is the
// question its caller has to put to answer with an index: a walk that ran and
// matched nothing is not the same answer as one that never ran, and a start
// above the values is not the same answer as one below them.
//
// One value rather than a pair of booleans because they are exclusive and
// because a caller reading them separately is how the walk's own miss came to
// be answered with a start's — see lineSearchAt, which is the reading that
// needs all three apart.
type missKind int

const (
	missNone missKind = iota
	missWalked
	missBelow
	missAbove
)

// searchElements walks the elements the way the group asks and returns the
// position of the match it wanted, 0-based, and — where nothing matched —
// how the walk came to nothing.
//
// missBelow is the half the two out-of-range starts do not share. A start past
// the *end* leaves each letter its own miss, and a start before the
// *beginning* gives both forward and backward the backward one: measured
// 2026-09-12 on zsh 5.9.2 with `a=(p q r p t)`, `${a[(ib:-6:)p]}` is 0 where
// `${a[(ib:6:)p]}` is 6, and `${a[(Ib:-6:)p]}` and `${a[(Ib:6:)p]}` are both
// 0. So the direction decides the miss only when the start is above the
// array, and below it the answer is the index no element has whichever way
// the walk would have run (#1534).
//
// A *scalar* does not do this — `s="hello world"; ${s[(ib:-12:)l]}` is 12,
// the ordinary forward miss — which is why the answer is here rather than in
// searchStart, where both walks would inherit it.
func (r *Runner) searchElements(
	g *syntax.SubscriptFlags,
	search byte,
	elems []string,
) (at int, found bool, miss missKind) {
	matches := r.subscriptMatcher(g, false)
	back := search == 'R' || search == 'I'
	from, within := r.searchStart(g, len(elems), back)
	if !within {
		// A start outside the array is not clamped to its end: measured,
		// with five elements `${a[(Ib:6:)*a]}` is 0 and `${a[(ib:6:)*a]}` is
		// 6, so neither direction searches at all.
		if from < 0 {
			return 0, false, missBelow
		}
		return 0, false, missAbove
	}
	want := r.searchNth(g)
	step := 1
	if back {
		step = -1
	}
	for i := from; i >= 0 && i < len(elems); i += step {
		if !matches(elems[i]) {
			continue
		}
		if want--; want == 0 {
			return i, true, missNone
		}
	}
	return 0, false, missWalked
}

// scalarSearchIndex is searchIndex over a plain string: the character
// position the search names, counted from the dialect's base and whether or
// not anything matched. What the four letters count through here is the
// string's *characters*.
//
// Measured on zsh 5.9.2, the one shell with the construct, with
// `s="hello world"`:
//
//	${s[(i)l]}     3    the position of the first match
//	${s[(I)l]}     10   and of the last
//	${s[(r)l]}     l    which position `r` reads the character at
//	${s[(R)[hd]]}  d    so `r` and `R` part where the characters do
//	${s[(i)wor]}   7    the operand matches a *substring*, not one character
//	${s[(r)wor]}   w    and what `r` answers is still one character
//
// So it is not the array's search over the one-element list a scalar is
// otherwise read as — that would make `${s[(r)wor]}` the whole string — and
// not a search over each character on its own either, which would make every
// multi-character operand a miss. It is the array's walk with a *prefix*
// match at each position, and `r` and `R` are the index that walk found read
// as an ordinary subscript: `${s[(r)z]}` and `${s[(R)z]}` are both empty
// because the misses are `${s[12]}` and `${s[0]}`, and neither of those is a
// character either.
//
// The miss indices are therefore the array's, one past the last and one
// before the first, and `(e)`, `(n:expr:)` and `(b:expr:)` are read here as
// they are there: measured, `${s[(ie)lo]}` is 4, `${s[(in:2:)l]}` is 4 and
// `${s[(ib:5:)l]}` is 10.
//
// The character is the locale's rather than a byte, because r.units is:
// measured under a UTF-8 locale `s="héllo"; ${s[(i)l]}` is 3 there and
// under `LC_ALL=C` it is 4.
//
// One position past the last character is walked, which the walk over an
// array's elements has no equivalent of because only an empty match can land
// there: measured, `${s[(I)*]}` on eleven characters is 12 where
// `${s[(I)?]}` is 11.
//
// An *empty* string is the exception to all of it, and is measured rather
// than derived: `e=; ${e[(i)x]}`, `${e[(I)x]}` and `${e[(i)*]}` are every one
// of them 0, where the rule above makes the first and the third 1. A name
// holding nothing at all is a different answer again — empty rather than a
// number — and flaggedSubscript answers that one before this is reached.
func (r *Runner) scalarSearchIndex(g *syntax.SubscriptFlags, search byte, chars []string, v string) int {
	base, n := r.arrayBase(), len(chars)
	if n == 0 {
		return base - 1
	}
	back := search == 'R' || search == 'I'
	miss := base + n
	if back {
		miss = base - 1
	}
	from, within := r.scalarSearchStart(g, n, back)
	if !within {
		return miss
	}
	// Byte offsets rather than a join per position, so the remainder handed to
	// the matcher is a slice of the value itself: one match call per position
	// and nothing copied.
	offs := make([]int, n+1)
	for i, c := range chars {
		offs[i+1] = offs[i] + len(c)
	}
	matches := r.subscriptMatcher(g, true)
	want := r.searchNth(g)
	step := 1
	if back {
		step = -1
	}
	for i := from; i >= 0 && i <= n; i += step {
		if !matches(v[offs[i]:]) {
			continue
		}
		if want--; want == 0 {
			return base + i
		}
	}
	return miss
}

// scalarSearchStart is searchStart with the one difference a walk over
// characters has: a backward search that was not told where to begin begins
// one *past* the last character, where an empty match can still land.
//
// Measured, `${s[(I)*]}` on eleven characters is 12. `(b:expr:)` does not
// reach that position — `${s[(Ib:12:)*]}` is 0 — so a start named explicitly
// is one of the characters or nowhere at all, which is what searchStart
// already says.
func (r *Runner) scalarSearchStart(g *syntax.SubscriptFlags, n int, back bool) (from int, within bool) {
	if g.Begin == "" && back {
		return n, true
	}
	return r.searchStart(g, n, back)
}

// subscriptMatcher is the test one element has to pass, built once for the
// whole walk.
//
// prefix asks the other question the same operand answers: whether it matches
// at the *start* of what it is handed rather than the whole of it, which is
// the question a search over a string's characters asks — see searchScalar.
// One function rather than two because everything below this line is the
// operand's rule and not the subject's, and a second copy of it is how the
// quoting rule the next paragraph describes would come to hold in one search
// and not the other.
//
// The operand is a pattern unless `(e)` says otherwise, and in either case it
// is the subscript's text *as written* with its substitutions performed —
// there is no quoting inside a subscript at all. Measured, three ways:
// `${a[(r)"beta"]}` finds an element whose value is the six characters
// `"beta"` and not the four; `${a[(r)"$h"]}` with `h=beta` finds that same
// six-character element, so the quotes stayed while the value was
// substituted; and `${a[(re)"beta"]}` does the same under exact matching, so
// this is the operand's rule rather than the pattern's.
//
// The consequence for the pattern half is that a substituted value's
// metacharacters are simply live, with nothing to override: `g='be*';
// ${a[(r)$g]}` finds `beta` in the shell that has the construct while
// `${(@)a:#$g}` in the same shell removes nothing, and the difference is that
// only one of the two is a quoting context.
func (r *Runner) subscriptMatcher(g *syntax.SubscriptFlags, prefix bool) func(string) bool {
	operand := r.searchPatternOperand(g)
	if strings.ContainsRune(g.Flags, 'e') {
		if prefix {
			return func(el string) bool { return strings.HasPrefix(el, operand) }
		}
		return func(el string) bool { return el == operand }
	}
	if prefix {
		// A pattern matching a prefix of `s` is that pattern with a `*` after
		// it matching the whole of `s`, which is one match call per position
		// rather than one per position and length. Measured to be the same
		// reading: `${s[(i)l*]}` is 3 and `${s[(I)l*]}` is 10 on
		// `hello world`, which is where `l` itself is found rather than where
		// a longest match would end.
		operand += "*"
	}
	return func(el string) bool { return r.matchPatternR(operand, el, patternInAWord) }
}

// searchPatternOperand is a search group's operand, rendered for the matcher:
// with its backslashes kept, except the one in front of a `"` where
// syntax.SubscriptFlags.PatternSpendsAnEscapedQuote says it is spent.
func (r *Runner) searchPatternOperand(g *syntax.SubscriptFlags) string {
	if g.PatternSpendsAnEscapedQuote {
		return r.renderSubscript(g.Arg, func(c string) bool { return c != `"` && searchKeepsEscape(c) })
	}
	return r.renderSubscript(g.Arg, searchKeepsEscape)
}

// searchOperand renders a subscript search's operand: every substitution
// performed, and every other character — quotes and backslashes included —
// left exactly where it was written.
//
// The quote characters are put back because the *lexer* took them off. It
// reads the operand as it reads any word, which is right for the ordinary
// subscript behind a flag group and wrong for the search in front of it, and
// a word is the only shape that carries where a substitution is.
func (r *Runner) searchOperand(w *syntax.Word) string {
	return r.renderSubscript(w, func(string) bool { return true })
}

// renderSubscript is that rendering with a say over which escapes keep
// their backslash: keepEscape is handed the escaped character and answers
// whether the backslash stays in front of it. The search operand keeps every
// one, because the matcher reads them; an associative key keeps only some —
// see keyKeepsEscape.
func (r *Runner) renderSubscript(w *syntax.Word, keepEscape func(string) bool) string {
	if w == nil {
		return ""
	}
	// Taken for this rendering only: a subscript inside one of its
	// expansions is rendered for a lookup, and nothing puts stand-ins back
	// there.
	standIns := r.quoteStandInsOut
	r.quoteStandInsOut = false
	defer func() { r.quoteStandInsOut = standIns }()
	value := func(v string) string {
		if standIns {
			return escapeQuoteStandIns(v)
		}
		return v
	}
	var b strings.Builder
	open := syntax.Unquoted
	quote := func(q syntax.Quoting) string {
		switch q {
		case syntax.SingleQuoted:
			return "'"
		case syntax.DoubleQuoted:
			return `"`
		}
		return ""
	}
	for _, s := range w.Spans {
		// A run of spans inside one pair of quotes is one pair of quotes:
		// `"ab$h"` is `"ab` plus the value plus `"`, not a pair around each
		// of its three pieces.
		q := s.Quoting
		if q == syntax.BackslashQuoted || q == syntax.DollarSingleQuoted {
			q = syntax.Unquoted
		}
		if q != open {
			b.WriteString(quote(open))
			b.WriteString(quote(q))
			open = q
		}
		switch s.Quoting {
		case syntax.BackslashQuoted:
			// One character each, so this cannot use the run above: `\*\?`
			// is two backslashes and not one.
			if keepEscape(s.Value) {
				b.WriteString(`\`)
			}
			b.WriteString(s.Value)
			continue
		case syntax.DollarSingleQuoted:
			b.WriteString("$'" + s.Value + "'")
			continue
		}
		switch s.Kind {
		case syntax.ParamExp:
			b.WriteString(value(r.expandParam(s.Param)))
		case syntax.CommandSubst:
			// Named rather than left to r.expandingWord: this road builds
			// the operand itself rather than going through the word loop, so
			// nothing has said which word these spans belong to. The hold is
			// what keeps one substitution in a subscript to one run across
			// both roads — see subscriptSubstHold (#3240).
			b.WriteString(value(r.subscriptSubst(w, s)))
		case syntax.ArithSubst:
			v, ok := r.subscriptArith(w, s)
			if !ok {
				return ""
			}
			b.WriteString(v)
		default:
			if s.Quoting == syntax.SingleQuoted {
				b.WriteString(r.singleQuotedSubscriptText(s.Value, keepEscape))
				continue
			}
			if s.Quoting == syntax.DoubleQuoted {
				b.WriteString(doubleQuotedSubscriptText(s.Value, keepEscape))
				continue
			}
			b.WriteString(s.Value)
		}
	}
	b.WriteString(quote(open))
	return b.String()
}

// doubleQuotedSubscriptText is the text between a pair of double quotes in a
// subscript, written back with the escapes it was written with. The quotes go
// back around it, so their escapes have to come back too; keepEscape, the same
// answer an unquoted escape gets, decides which ones.
//
// The lexer has already spent two kinds of escape by the time this sees the
// text. A `\"` arrives as a bare `"`, so it gets its backslash back when
// keepEscape keeps one there. A `\(` arrives with its backslash intact, because
// inside double quotes it is not an escape at all, so the backslash goes when
// keepEscape drops one there. Measured 2026-12-26 on zsh 5.9.3 (`-f`, a script
// file), with `b=X`, listing the key each `h[KEY]=1` left (#7803):
//
//	h["q\"$b"]    "q\"X"     ours wrote "q"X"
//	h["a\]b"]     "a]b"      ours wrote "a\]b", as for ( ) [ { }
//	h["a\*b"]     "a\*b"
//	h["a\\\(b"]   "a\(b"
//	h["a\\\"b"]   "a\\"b"
//	h["a\\\\b"]   "a\\b"
//
// A search operand keeps every escape, so with `"a\"b"` and `"a"b"` both in
// the array, `${a[(i)"a\"b"]}` finds the first.
func doubleQuotedSubscriptText(text string, keepEscape func(string) bool) string {
	if !strings.ContainsAny(text, `"\`) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '"' && keepEscape(`"`):
			b.WriteString(`\"`)
			continue
		case c == '\\' && i+1 < len(text) && strings.IndexByte("()[]{}", text[i+1]) >= 0 &&
			!keepEscape(text[i+1:i+2]):
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// singleQuotedSubscriptText is what the text between a pair of single quotes
// in a subscript comes to where the subscript is no quoting context: read as
// though the quotes were not there, its substitutions performed and its
// escapes taken as the rest of the subscript takes them, the quotes then put
// back around it by the caller.
//
// Measured on zsh 5.9.2 (`-f`, a script file under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`), 2026-10-03, with `b=X`, listing the key each
// store left (#5268):
//
//	h['a$b']=1          'aX'
//	h['1$(echo Q)']=1   '1Q'
//	h['3${b}c']=1       '3Xc'
//	h['4$((1+1))']=1    '42'
//	h['6`echo T`']=1    '6T'
//	h['2\$b']=1        '2$b'      an escaped $ is spent, as outside them
//	h['2a\\b']=1      '2a\b'
//	h['1a\"b']=1       '1a\"b'    and an escaped quote keeps its backslash
//	h['4"x"']=1         '4"x"'
//	h['7 a  b ']=1      '7 a  b '
//
// and a search operand alike: with `'aX'` the third element,
// `${a[(i)'a$b']}` is 3.
//
// **Only where the subscript is no quoting context.** The as-written key is
// rendered in every dialect and the question that picks between it and the
// quoted one is asked afterwards, so a substitution performed here is
// performed whichever key wins. In bash and ksh93 the single quotes stop it:
// `${h['$(touch marker)']}` makes no file there, and made one here (#5569).
// Read rather than asked, because the ask that decides comes later and an
// answer this cannot see — no dialect chosen — is the quoted reading's.
func (r *Runner) singleQuotedSubscriptText(text string, keepEscape func(string) bool) string {
	if r.sem().SubscriptIsAQuotingContext != No {
		return text
	}
	if !strings.ContainsAny(text, "$`\\") || strings.ContainsAny(text, quoteStandIns) {
		return text
	}
	e, ok := r.reference("x[" + standInQuotes(text) + "]")
	if !ok || e.Index == nil {
		return text
	}
	return r.renderWithStandIns(e.Index, keepEscape)
}

// searchKeepsEscape answers, for a search operand, whether a backslash stays
// in front of the character it escapes: everywhere but before `$` and a
// backquote, which are not pattern characters and so have nothing for the
// matcher to read the escape as.
//
// Measured 2026-10-01 on zsh 5.9.2 (`-f`, a script file under `env -i
// PATH=/usr/bin:/bin LC_ALL=C`), with both `aCb` and `a\Cb` in the array and
// the operand spelled `a\Cb`: `(r)`, `(R)`, `(i)`, `(I)` and `(re)` all find
// `aCb` for `$` and a backquote, and for every other character tried —
// `\`, `(`, `)`, `[`, `]`, `*`, `?`, `#`, `~`, `{`, `}`, `"`, `'`, a letter
// — find what they found before this, the escape left for the matcher. Here
// all of them kept it, so `${a[(r)a\$b]}` looked for four characters and
// found nothing (#5269).
//
// It is not keyKeepsEscape, and the two parting is measured: a key drops
// the backslash before `{` and `}` as well and a search keeps it. The two
// share only the two characters a pattern never reads.
//
// **Nor before a backslash**, which is the escape taken off and the backslash
// left — and then the matcher reads that one: measured 2026-10-02 on the same
// shell over `a=('a\b' ab 'a?' '\' '?')`, `$a[(i)a\\b]` is 1, `a\\?` is
// 3, `\\\\` is 4 and `\\?` is 5, where keeping it made each a literal
// backslash too many (#5152). A backslash that arrives in a *value* is the
// matcher's from the start and is unaffected: `p='a\?'; $a[(i)$p]` is 3 in
// both.
func searchKeepsEscape(c string) bool { return c != "$" && c != "`" && c != `\` }

// searchStart is the 0-based element the walk begins at, and whether that is
// an element at all.
//
// `(b:expr:)` names it in the array's own base, a negative one counting back
// from the end — measured, with five elements `b:-1:` is the fifth and
// `b:-5:` the first. Without the flag the walk begins at whichever end the
// direction implies.
func (r *Runner) searchStart(g *syntax.SubscriptFlags, n int, back bool) (from int, within bool) {
	if g.Begin == "" {
		if back {
			return n - 1, n > 0
		}
		return 0, n > 0
	}
	begin, ok := r.subscriptIndex(g.Begin)
	if !ok {
		return 0, false
	}
	base := r.arrayBase()
	if begin < 0 {
		// The same counting an ordinary negative subscript does, so `b:-1:`
		// and `${a[-1]}` name one element.
		from = n + begin
	} else {
		from = begin - base
		if from < 0 {
			// Measured: `b:0:` where the base is 1 starts at the first
			// element rather than nowhere.
			from = 0
		}
	}
	return from, from >= 0 && from < n
}

// searchNth is which match the group asked for, counting from 1.
//
// `(n:expr:)` is an arithmetic expression and not a numeral — measured,
// `(rn:1+1:)` is the second match — and anything below one is one, which is
// also measured: `(rn:0:)` is the first.
func (r *Runner) searchNth(g *syntax.SubscriptFlags) int {
	if g.Nth == "" {
		return 1
	}
	nth, ok := r.subscriptIndex(g.Nth)
	if !ok || nth < 1 {
		return 1
	}
	return nth
}

// searchAssoc answers a flag group's search over an associative array, which
// is a different construct from the ordered array's search wearing the same
// four letters. Measured against zsh 5.9.2 with `m=(a 1 b 2)`:
//
//	${m[(i)a]}   a       the first matching *key*, not an index
//	${m[(I)*]}   a b     *every* matching key, not the last one
//	${m[(r)2]}   2       the first value whose *value* matched
//	${m[(R)*]}   1 2     every such value
//
// So the case of the letter is the count rather than the direction — there is
// no "last match" here to be the mirror of a first — and which half of the
// pair is searched is the letter itself: `i` and `I` read the keys, `r` and
// `R` the values. `${m[(i)zzz]}` and `${m[(I)zzz]}` are both nothing at all
// rather than the out-of-range index an ordered array answers with, and that
// nothing is a *set* empty list: measured, `${m[(I)zz]-none}` is empty where
// `${m[zz]-none}` is `none`, so the search always has an answer even when the
// answer is no keys.
//
// Two of the modifiers the ordered array's search reads are *ignored* here,
// which is measured rather than assumed and is why searchStart and searchNth
// are not called: with three matching keys `${m[(in:3:)a*]}` and
// `${m[(ib:2:)a*]}` are both the first of them, so neither `(n:expr:)` nor
// `(b:expr:)` moves the search. `(e)` is read, through the same matcher the
// ordered search uses: `${m[(Ie)a*]}` finds the key spelled `a*` and not the
// key `aa`.
//
// The order the matches come back in is the order the table lists its keys —
// zsh's is its hash's, ours is sorted, and the two agree on the *invariant*
// that `${m[(I)*]}` is `${(k)m}` filtered rather than on any particular
// sequence. AssocArray.keys() says why a deterministic order is worth having
// where the shells promise none.
func (r *Runner) searchAssoc(e *syntax.ParamExpr, a AssocArray, g *syntax.SubscriptFlags, search byte) []string {
	if search == 'k' || search == 'K' {
		return r.assocKeyFlag(e, a, g, search == 'K')
	}
	found := r.assocSearchKeys(e, a, g, search)
	return assocSearchWords(e, a, found, search == 'i' || search == 'I')
}

// keySearchWithoutValues answers `(i)` and `(I)` over a produced table from
// its keys-only reading, when it has one and nothing in the expansion asks
// for a value: the same keys, in the same order, matched the same way as
// assocSearchKeys over the whole table, without producing a value for any of
// them. A `(v)` in the expansion's own flags wants the values, so it takes
// the whole table as before. See SetDynamicAssocKeys.
//
// The reason is cost. zsh's `$parameters` describes every parameter in the
// shell, and a prompt theme that asks `${#parameters[(I)PREFIX_*]}` on every
// redraw paid for a description of a thousand names to count two (#6363).
func (r *Runner) keySearchWithoutValues(e *syntax.ParamExpr, search byte) ([]string, bool) {
	if search != 'i' && search != 'I' {
		return nil, false
	}
	if e.HasFlags && strings.ContainsRune(baseFlags(e.Flags), 'v') {
		return nil, false
	}
	keys, ok := r.producedAssocKeys(e.Name)
	if !ok {
		return nil, false
	}
	matches := r.subscriptMatcher(e.IndexFlags, false)
	var found []string
	for _, k := range keys {
		if !matches(k) {
			continue
		}
		found = append(found, k)
		if search == 'i' {
			break
		}
	}
	return found, true
}

// assocSearchKeys is the walk itself: the keys a table search matched, in the
// order the table lists them.
//
// Split out from searchAssoc because two callers need different halves of the
// same walk. The expansion wants what the letters *substitute* — a key, a
// value, or nothing — and `[[ -v ]]` wants only whether anything **matched**,
// which is not a question the substituted text can answer: measured 2026-09-29
// on zsh 5.9.2 with `typeset -A m=(key val blank ”)`, `[[ -v 'm[(r)]' ]]` is
// **set** and `[[ -v 'm[(r)zz]' ]]` is unset, and both substitute the empty
// string. Reading set-ness off the value would have made the first of those
// unset, and every other row in that table would still have agreed.
func (r *Runner) assocSearchKeys(e *syntax.ParamExpr, a AssocArray, g *syntax.SubscriptFlags, search byte) []string {
	matches := r.subscriptMatcher(g, false)
	byKey := search == 'i' || search == 'I'
	every := search == 'I' || search == 'R'
	found := make([]string, 0, len(a))
	for _, k := range r.assocKeys(e.Name, a) {
		subject := a[k].scalar()
		if byKey {
			subject = k
		}
		if !matches(subject) {
			continue
		}
		found = append(found, k)
		if !every {
			break
		}
	}
	return found
}

// assocKeyFlag is `(k)` and `(K)` over a table, which is the one place the
// pair is not `(r)` and `(R)` under another spelling: the match is turned
// around, and the table's **keys are the patterns** the subscript is matched
// against (#5278). `(k)` answers the first key that matches and `(K)` every
// one.
//
// Measured on zsh 5.9.2, 2026-10-01, with `h=('a*' star 'b?' q x plain '\*' bs)`:
//
//	${h[(k)abc]}     star   the key `a*` matches `abc`
//	${h[(K)b1]}      q      and `b?` matches `b1`
//	${h[(k)x]}       plain  a key with no pattern in it matches itself
//	${h[(k)*]}       bs     the key `\*` is a pattern for a literal star
//	${h[(k)\*]}      ``     the subscript keeps its backslash, so nothing matches
//	"${h[(k)x\"]}"   the value under `x"`: the subscript is read as a key is,
//	                 so double quotes spend the backslash in front of a quote
//	${h[(ke)abc]}    star   `(e)` changes nothing here, nor does `(n:2:)`
//
// and `setopt extendedglob` reaches the keys: `(#i)AB` matches `ab`.
//
// The earlier reading here was an exact lookup (#1986), and every row it was
// measured on still agrees: `m=(aa 1 bb 2)` answers `${m[(k)a*]}` with
// nothing because neither `aa` nor `bb`, read as a pattern, matches the text
// `a*`. A table with no pattern characters in its keys cannot tell the two
// readings apart, which is how the first one survived.
//
// "First" is the table's listing order, as for every other search here: zsh
// takes the first key its own `${(k)h}` lists that matches, and ours lists
// sorted. The two agree wherever one key matches.
func (r *Runner) assocKeyFlag(e *syntax.ParamExpr, a AssocArray, g *syntax.SubscriptFlags, every bool) []string {
	subject := r.assocKeyIn(g.Arg, e.EnclosedInDoubleQuotes || e.InsideASubscript)
	var found []string
	for _, k := range r.assocKeys(e.Name, a) {
		if hasUnterminatedBracket(k, r.emptyBracketCompiles()) ||
			r.lang().PatternAlternation && hasUnterminatedPatternGroup(k, r.emptyBracketCompiles()) {
			// A key that is not a well-formed pattern matches nothing, and
			// says nothing: measured, keys `[`, `[a` and `a(b` answer the
			// very text they are spelled with as empty, at 0, where matching
			// them as a pattern would refuse the bracket out loud.
			continue
		}
		if !r.matchPatternR(k, subject, patternInAWord) {
			continue
		}
		found = append(found, k)
		if !every {
			break
		}
	}
	if len(found) == 0 {
		return nil
	}
	return assocSearchWords(e, a, found, false)
}

// assocSearchWords is which half of each matched pair the expansion asked
// for, which the *expansion's* own flag group decides where it wrote one.
//
// Measured, and the same answer whichever letter did the searching:
// `${(k)m[(R)*]}` is the keys, `${(v)m[(i)*]}` the value of the one match,
// and `${(kv)m[(I)*]}` key and value as two consecutive words each. Without
// either letter the search's own half is what comes back — keys for `i` and
// `I`, values for `r` and `R` — which is the rule the four letters carry on
// their own.
func assocSearchWords(e *syntax.ParamExpr, a AssocArray, keys []string, byKey bool) []string {
	// baseFlags rather than the group itself: a `(P)` makes this search the
	// *name* the expansion is really about, and the two letters are then the
	// indirection's to answer. Measured, `${(kP)m[(r)tab]}` is the keys of
	// `tab` where reading `k` here answered whatever the matched key named.
	flags := baseFlags(e.Flags)
	hasK := e.HasFlags && strings.ContainsRune(flags, 'k')
	hasV := e.HasFlags && strings.ContainsRune(flags, 'v')
	out := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		switch {
		case hasK && hasV:
			out = append(out, k, a[k].scalar())
		case hasK:
			out = append(out, k)
		case hasV || !byKey:
			out = append(out, a[k].scalar())
		default:
			out = append(out, k)
		}
	}
	return out
}

// assocSearchSubscript reports whether this subscript is a flag group
// searching an associative array, which is the one subscript that names
// *several* elements without being written `[@]` or `[*]` or as a range.
//
// Three readings ask, and they have to agree or the same expansion is a list
// in one and a string in another: `${#m[(I)*]}` is the match count,
// `"${m[(I)*]}"` is one field with the matches joined, and `${(on)m[(I)*]}`
// hands the flag group a list to sort. The third is the shape a real plugin
// manager writes, twenty-six times.
func (r *Runner) assocSearchSubscript(e *syntax.ParamExpr) bool {
	if e.IndexFlags == nil {
		return false
	}
	if lastOf(e.IndexFlags.Flags, searchSubscriptFlags) == 0 {
		return false
	}
	isAssoc := r.assocDeclared(e.Name)
	return isAssoc
}

// refuseSubscriptFlag says which flag was not carried, naming the subscript
// as it was written.
func (r *Runner) refuseSubscriptFlag(e *syntax.ParamExpr, flag, where string) {
	r.diagf("${%s}: the (%s) subscript flag is not implemented%s\n",
		r.paramSubject(e), flag, where)
	r.expandErr = true
}

// reportSubscriptFlag is the same refusal where it reaches its caller as a
// *status* rather than through either of the two roads below: `unset` writes
// one complaint per operand and goes on to the next, so a flag on the
// expansion path would fail a later word that has nothing wrong with it, and
// ending the line would stop a builtin the shell lets run on.
func (r *Runner) reportSubscriptFlag(e *syntax.ParamExpr, flag, where string) {
	r.diagf("${%s}: the (%s) subscript flag is not implemented%s\n",
		r.paramSubject(e), flag, where)
}

// refuseAssignSubscriptFlag is the same refusal on the left of `=`, where the
// failure has to reach a caller by a different road.
//
// A read's refusal reaches one through expandErr: the command path consults
// it, abandons the word and fails. An assignment never passes that way. The
// operand was refused, nothing was written, and the line went on to report
// whatever the command *before* it had left — so a script testing `$?` after
// one of these was told it had succeeded (#1536). Nothing was wrong with the
// value, because there was no value; what was wrong is that the whole point
// of refusing by name is to be visible to a caller and not only to a reader
// of stderr.
//
// Fatal, which is where the two sides meet again: the read side's refusal
// ends the line at 1 through the expansion path, a bad *subscript* on the
// left of `=` is already fatal here — see setArrayElem — and the shell with
// the construct ends the line at 1 for each of the shapes this refuses.
func (r *Runner) refuseAssignSubscriptFlag(e *syntax.ParamExpr, flag, where string) {
	r.refuseSubscriptFlag(e, flag, where)
	r.fatalQuiet()
}

// lastOf is the last character of s that is in set, or 0 for none.
func lastOf(s, set string) byte {
	last := byte(0)
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(set, s[i]) >= 0 {
			last = s[i]
		}
	}
	return last
}

// flaggedAssignIndex is the element `a[(r)y]=Q` names, as a subscript.
//
// The read side answers a search with the element's *value* for `r` and `R`
// and its *index* for `i` and `I`; an assignment wants the index either way,
// which is the whole of the difference and the reason this is not
// flaggedSubscript with a flag on it.
//
// Measured 2026-09-07 on zsh 5.9.2, which is the one shell with the
// construct, with `b=(x y z)`:
//
//	b[(r)y]=Q          x Q z    the matched element is replaced
//	b[(re)y]=Q         x Q z    and exact matching selects the same one
//	b[(R)x]=Q          on (x y x): x y Q — the reverse search takes the last
//	b[(i)y]=W          x W z
//	b[(I)y]=W          x W z
//	b[(i)nomatch]=W    x y z W  one past the last element, so it appends
//	b[(r)y]+=Q         x yQ z   the element joined rather than replaced
//
// A search that finds nothing under `r` or `R` writes nowhere at all — those
// two answer with an element and there is none — where `i` answers the index
// after the last and `I` the one before the first. `I` missing is the index
// no element has, and writing there is refused rather than guessed.
func (r *Runner) flaggedAssignIndex(a *syntax.Assign) (int, bool) {
	return r.flaggedTargetIndex(&syntax.ParamExpr{
		Name: a.Name, Index: a.Index, IndexFlags: a.IndexFlags,
	}, true)
}

// flaggedAssignPlace is flaggedAssignIndex where the caller can splice a span
// as well as write an element: see flaggedTarget.
func (r *Runner) flaggedAssignPlace(a *syntax.Assign) (flaggedTarget, bool) {
	return r.flaggedTargetPlace(&syntax.ParamExpr{
		Name: a.Name, Index: a.Index, IndexFlags: a.IndexFlags,
	}, true)
}

// flaggedTargetIndex is flaggedAssignIndex over the node rather than over an
// assignment, so that `unset 'a[(r)y]'` names its element by the same rule
// `a[(r)y]=Q` names one.
//
// Both sides want the *index* — the read side is the one that answers with a
// value for `r` and `R` — so there is one function and not two. `unset`
// reaches it through a runtime parse of its operand, which is what gives the
// group's operand a word to hang on (#1275); the assignment reaches it with
// the word the parser already made.
//
// endsTheLine is the one thing the two sides do not share. A refusal on the
// left of `=` is fatal, because nothing was written and the line must not
// report the status of whatever came before it (#1536). `unset` reports per
// operand and goes on to the rest of them — measured, the shell with the
// construct complains about `unset 'b[(w)y]'` and runs the next command —
// which is the same shape it already has for a subscript that will not
// evaluate.
func (r *Runner) flaggedTargetIndex(e *syntax.ParamExpr, endsTheLine bool) (int, bool) {
	p, ok := r.flaggedTargetPlace(e, endsTheLine)
	if !ok {
		return 0, false
	}
	if p.span {
		// A span of characters where this caller can take one subscript, so
		// there is nothing here it can be handed: the line the group
		// selected is as many characters as it is long, and the index of its
		// first one would put the value inside it. Refused by name rather
		// than answered with a plausible wrong string — the two callers that
		// splice ask for the place itself. See flaggedTargetPlace.
		if endsTheLine {
			r.refuseAssignSubscriptFlag(e, "f", " where a line of a string is written")
		} else {
			r.reportSubscriptFlag(e, "f", " where a line of a string is written")
		}
		return 0, false
	}
	return p.from, true
}

// flaggedTarget is the place a subscript's flag group names on the left of a
// store: one element, or — where `(f)` counts a string's lines — the span of
// characters the line covers.
//
// The span is the whole of why this is a type and not an int. A line is as
// many characters as it is long, so the index of its first one is not the
// place: `v[(f)2]=ZZ` on `$'aa\nbb\ncc'` would give `aa\nZZbb\ncc` rather
// than `aa\nZZ\ncc`. Both ends come from one resolve of the line, so nothing
// can find the start and the end by two different rules.
type flaggedTarget struct {
	from, to int
	// span says the pair is a character range rather than one subscript
	// written twice, so a caller that cannot splice must refuse rather than
	// take `from` — which a one-character line would otherwise let through.
	span bool
}

// flaggedTargetPlace is flaggedTargetIndex before the answer is narrowed to a
// single subscript: see flaggedTarget.
func (r *Runner) flaggedTargetPlace(e *syntax.ParamExpr, endsTheLine bool) (flaggedTarget, bool) {
	g := e.IndexFlags
	a := &syntax.Assign{Name: e.Name, Index: e.Index, IndexFlags: g}
	refuse := func(flag, where string) {
		if endsTheLine {
			r.refuseAssignSubscriptFlag(e, flag, where)
			return
		}
		r.reportSubscriptFlag(e, flag, where)
	}
	one := func(idx int, ok bool) (flaggedTarget, bool) {
		return flaggedTarget{from: idx, to: idx}, ok
	}
	for _, c := range g.Flags {
		if !strings.ContainsRune(implementedSubscriptFlags, c) {
			refuse(string(c), "")
			return one(0, false)
		}
	}
	if subscriptCountsLines(g) && r.subscriptTargetIsAString(e) {
		return r.lineTargetSpan(e, refuse)
	}
	search := lastOf(g.Flags, searchSubscriptFlags)
	if search == 0 {
		// Nothing to select by, so the operand is an ordinary subscript —
		// which is the read side's rule and measured to be this side's too:
		// `b[(e)2]=Q` on `(x y z)` is `x Q z` in the shell with the
		// construct. The *empty* group is the one shape that is not, and it
		// is `bad pattern` there and a parse error here, so neither writes.
		idx, err := r.subscriptValue(r.joinWord(g.Arg))
		if err != nil {
			text := r.subscriptAsWritten(a.Index)
			if endsTheLine {
				r.fatal("%s\n", r.subscriptFailure(text, err))
			} else {
				r.badSubscriptToUnset(text, err)
			}
			return one(0, false)
		}
		return one(idx, true)
	}
	if isAssoc := r.assocDeclared(a.Name); isAssoc {
		// A search over a table names several elements and no place to write,
		// and answering with the ordered array's rule would write to a
		// plausible wrong key. The shell's own sentence for it, through the
		// one place that words it — the roads that can also reach the
		// *key* reading decide before they get here, so this is the safety
		// net rather than the ordinary path (#2288).
		r.refuseTableSliceWrite(a.Name, endsTheLine)
		return one(0, false)
	}
	// `k` and `K` are `r` and `R` on everything but a table, which the branch
	// above has just ruled out — see orderedSearchLetter. The letter as
	// *written* is kept for the refusals below, which name it.
	letter := string(search)
	search = orderedSearchLetter(search)
	elems, scalar, held := r.subscriptTarget(e)
	if scalar && held {
		// A search over a plain string names a *character* position, and it
		// is the same position the read side answers — see searchScalar. It
		// used to be refused here, because the index it names was not
		// answered on this side either: `s=hello; s[3]=Q` left two spaces
		// and a `Q`, the string read as the array of one it otherwise is
		// with a third element written past it and the whole joined, so
		// handing the index on would have turned a refusal by name into that
		// value. The write answers a subscript on a string now (#1746), so
		// the index is handed on and the same store splices it in (#1532):
		// measured on zsh 5.9.2, `s=hello; s[(r)l]=Q` is `heQlo` and
		// `s[(I)l]=Q` is `helQo`, which is `${s[(r)l]}`'s position and
		// `${s[(I)l]}`'s.
		//
		// Whether the write then reaches a character or an element is
		// setArrayElem's to decide, exactly as it is for `s[3]=Q` — this
		// side only says *which* subscript, which is what the read side says
		// too.
		return one(r.searchIndex(g, search, subscriptSource{name: a.Name, elems: elems, scalar: true}), true)
	}
	at, found, miss := r.searchElements(g, search, elems)
	base := r.arrayBase()
	if found {
		return one(base+at, true)
	}
	if miss == missBelow {
		// The read side's rule reaches this side unchanged: a walk that
		// began before the array answers the *backward* miss, and that is
		// the index no element has. Measured 2026-09-12 on zsh 5.9.2 with
		// `b=(x y z p)`, `b[(ib:-6:)p]=Q` puts `Q` in front of every other
		// element exactly as `b[(Ib:-6:)p]=Q` does, and `b[(rb:-6:)p]=Q` is
		// `assignment to invalid subscript range` exactly as the `R` miss
		// is — so `i` and `r` take the answer below rather than the append
		// they take from a start *above* the array, and neither of the two
		// answers below is one this side can use (#1534).
		refuse(letter, " where the search began before the first element")
		return one(0, false)
	}
	switch search {
	case 'i', 'r':
		// One past the last element, which is what makes both of these an
		// append: measured, `b[(i)nomatch]=W` and `b[(r)nomatch]=Q` on
		// `(x y z)` each leave four elements with the new one last.
		return one(base+len(elems), true)
	}
	// `R` and `I` missing are not the same answer as each other in the shell
	// — the first is `assignment to invalid subscript range` and the second
	// puts the value at the *front* — and neither is the index one before the
	// first, which is what the read side answers and what an assignment
	// cannot use. Refused by name rather than guessed at; see the issue the
	// spec entry names.
	if search == 'R' && r.zeroSubscriptIsTheFirst() {
		// The same index 0, and on this side it writes the first element:
		// `b=(p q r); b[(R)nf]=X` is `X q r` with `ksh_zero_subscript` on,
		// where it is `assignment to invalid subscript range` without it.
		return one(base, true)
	}
	refuse(letter, " where nothing matched")
	return one(0, false)
}

// subscriptIsReadAsItsIndex reports whether `(k)` in front of an *ordinary*
// array's subscript makes the reading the index the subscript named rather
// than the element it selected.
//
// The letter is an association's first: `${(k)m[b]}` is the key. On an
// ordinary array the same letter reads the *index*, which is a different
// question with a different source and was left out of that change (#1515).
// Measured on zsh 5.9.2 with `x=(p q r)`:
//
//	${(k)x[2]}       2   the subscript itself
//	${(k)x[1+1]}     2   evaluated, not the text
//	${(k)x[-1]}      3   a negative counted forward from the end
//	${(k)x[-9]}      -5  and not clamped when it reaches past the first
//	${(k)x[9]}       9   nor when it reaches past the last
//	${(k)x[(r)q]}    2   a search answers with the index it matched at
//	${(k)x[(R)zz]}   0   and a miss with the index that letter names
//	${(k)x[(e)2]}    2   a group that selects nothing is still the index
//	${(k)x[1,2]}     invalid subscript (1)
//	${(k)x[@]}       p q r   the whole-array forms are the elements
//
// Four shapes are outside it, each measured rather than assumed. A **scalar**
// ignores the letter — `s=hello; ${(k)s[2]}` is `e` — which is why the source
// is asked rather than the name. `v` beside `k` puts the element back, as it
// does on an association. A `(P)` moves both letters to the indirection, so
// baseFlags is what is read here. And a **chain** is left alone: `a=(pqrs t)`
// gives `${(k)a[1][2]}` empty, `${(k)a[2][1]}` 2 and `${(k)a[1][-1]}` 1 in
// that shell, which is not monotonic in anything and so is an artifact rather
// than a rule to write down.
//
// A name holding nothing is answered before this is reached, and answers
// empty rather than an index: measured, `${(k)nosuch[2]}` is empty where
// `x=(); ${(k)x[2]}` is 2.
func (r *Runner) subscriptIsReadAsItsIndex(e *syntax.ParamExpr, src subscriptSource) bool {
	if !e.HasFlags || e.Inner != nil || len(e.Leading) > 0 || src.scalar {
		return false
	}
	flags := baseFlags(e.Flags)
	if !strings.ContainsRune(flags, 'k') || strings.ContainsRune(flags, 'v') {
		return false
	}
	isAssoc := r.assocDeclared(e.Name)
	return !isAssoc
}

// forwardSubscriptIndex is a subscript normalized to the index it names,
// which is what `(k)` substitutes: a negative one counted forward from the
// end, and anything else passed straight through however far out of range it
// is. Measured with three elements, `${(k)x[-1]}` is 3 and `${(k)x[-9]}` is
// -5, so the count is arithmetic rather than a clamp.
func (r *Runner) forwardSubscriptIndex(n, count int) int {
	if n < 0 {
		return r.arrayBase() + count + n
	}
	return n
}

// rangeEndFlags is what a flag group in a range *endpoint* may select by, and
// it is not the same set as a group anywhere else. Measured on zsh 5.9.2:
//
//	${a[(r)q,(r)r]}   q r   both ends search, and each answers an index
//	${a[(R)p,3]}      p q r a reverse search is the index it matched last at
//	${a[1,(i)r]}      p q r `i` and `I` are read in the *second* end
//	${a[1,(I)q]}      p q
//	${a[(i)q,2]}      invalid subscript (1)
//	${a[(I)q,3]}      invalid subscript (1)
//	${a[(ri)q,2]}     invalid subscript (1)  the last letter is what counts
//	${a[(ir)q,2]}     q                      and here it is `r`
//
// So the four letters are interchangeable in the end on the right and two of
// them are refused in the end on the left, where the group opens the whole
// subscript. Which is a fact about that position and not about the letters —
// `${a[(e)1,(i)r]}` is the whole array, so it is the *selecting* letter at
// the front of a pair that the shell will not read.
//
// A miss is an index like any other: `${a[(r)zz,-1]}` is empty because the
// start is one past the last element, and `${a[(R)zz,-1]}` is the whole array
// because the start is one before the first.

// flaggedRangeSubscript answers a subscript written as a pair whose ends
// carry flag groups of their own — see syntax.SubscriptRange, which is where
// the two ends were separated.
func (r *Runner) flaggedRangeSubscript(e *syntax.ParamExpr, src subscriptSource) ([]string, bool) {
	if !r.ask(r.sem().SubscriptCommaIsARange, "`${a[1,3]}` naming a range rather than one subscript") {
		// No dialect measured has flag groups without ranges, so there is
		// nothing here to answer with: the comma would be the arithmetic
		// operator and a flag group is not arithmetic. Reported the way the
		// subscript would have been had nothing taken it for a pair.
		idx := r.subscriptText(e.Index)
		if _, err := r.subscriptValue(idx); err != nil {
			r.diagf("%s\n", r.subscriptFailure(idx, err))
			r.expandErr = true
		}
		return nil, true
	}
	lo, ok := r.rangeEnd(e, e.IndexRange.Lo, src, true)
	if !ok {
		return nil, true
	}
	hi, ok := r.rangeEnd(e, e.IndexRange.Hi, src, false)
	if !ok {
		return nil, true
	}
	if e.IndexRange.Lo.Flags == nil && e.IndexRange.Hi.Flags == nil {
		lo, hi = r.zeroPairIsTheFirst(lo, hi)
	}
	// After both ends, so that an end that writes the array is seen by the
	// span it bounds. See Runner.elementReadIsDeferred.
	return r.rangeSpan(r.readDeferred(src), lo, hi), true
}

// rangeEnd is the subscript one end of such a pair comes to, as a number the
// range reading can use. See rangeEndFlags for what a group may say there.
func (r *Runner) rangeEnd(e *syntax.ParamExpr, end syntax.SubscriptEnd, src subscriptSource, first bool) (int, bool) {
	g := end.Flags
	if g == nil {
		return r.endSubscriptValue(end.Text)
	}
	for _, c := range g.Flags {
		if !strings.ContainsRune(implementedSubscriptFlags, c) {
			r.refuseSubscriptFlag(e, string(c), "")
			return 0, false
		}
	}
	search := lastOf(g.Flags, searchSubscriptFlags)
	if first && (search == 'i' || search == 'I') {
		r.diagf("%s\n", Wording(r.diag().SubscriptIsAnIndexAndARange, "invalid subscript"))
		r.expandErr = true
		return 0, false
	}
	if subscriptCountsLines(g) && src.scalar {
		// A line names two positions and an end takes the one it is:
		// measured, `${v[(f)2,(f)2]}` is the second line, so the pair began
		// where it begins and ended where it ends. See lineRangeEnd.
		return r.lineRangeEnd(g, end, orderedSearchLetter(search), src.elems[0], first)
	}
	if search == 0 {
		// A group that selects nothing leaves the end read as arithmetic,
		// which is the rule a group in front of a plain subscript follows
		// too: measured, `${a[(e)1,(e)2]}` is the first two elements.
		return r.endSubscriptValue(end.Text)
	}
	// And `k` and `K` are the `r` and `R` this end already reads: measured,
	// `${a[(k)q,3]}` and `${a[1,(k)r]}` are the spans `${a[(r)q,3]}` and
	// `${a[1,(r)r]}` are. Neither is refused at the front, which is the
	// other half of that — only the two index letters are.
	letter := orderedSearchLetter(search)
	if !first && src.scalar {
		return r.scalarSearchEnd(g, letter, r.units(src.elems[0]), src.elems[0]), true
	}
	return r.searchIndex(g, letter, src), true
}

// scalarSearchEnd is the subscript a search names as the *second* end of a
// range over a string, by any of the four letters: where a match ends, not
// where it begins. So the walk
// is over the positions a match can end at, and each is taken where some
// stretch of the string ending there matches the operand whole.
//
// Measured 2026-10-02 on zsh 5.9.2, `-f`, with `a=abcdefg`:
//
//	${a[(r)cd,(r)ef]}     cdef      the end is where `ef` ends
//	${a[1,(r)c?e]}        abcde
//	${a[1,(r)c*]}         abc       the first position a match ends at,
//	${a[1,(r)c(d|de)]}    abcd      so the shortest
//	${a[2,(r)*]}          empty     an empty match ends before the first
//	${a[1,(R)c*]}         abcdefg   backward, the last position, so the
//	${a[2,(R)??]}         bcdefg    longest
//	${a[1,(Rn:2:)?]}      abcdef    the second match from the end
//	${a[1,(rb:4:)?]}      abc       a start of 4 is a first end of 3: the
//	${a[1,(Rb:4:)?]}      abc       stretch ending there may begin anywhere
//	${a[1,(Rb:4:)d]}      empty     and backward from 3 nothing ends in d
//	${a[1,(rb:-2:)?]}     abcde
//	${a[(r)cd,(i)ef]}     cdef      and an index letter the same: what
//	${a[2,(I)ef]}         bcdef     the end of a range reads is a position
//
// and the misses are scalarSearchIndex's: past the last character going
// forward, before the first going back. The first end of a range keeps the
// start of its match — `${a[(r)cd,-1]}` is `cdefg` (#5153).
func (r *Runner) scalarSearchEnd(g *syntax.SubscriptFlags, search byte, chars []string, v string) int {
	base, n := r.arrayBase(), len(chars)
	back := search == 'R' || search == 'I'
	miss := base + n
	if back {
		miss = base - 1
	}
	from, within := r.scalarSearchStart(g, n, back)
	if !within {
		return miss
	}
	offs := make([]int, n+1)
	for i, c := range chars {
		offs[i+1] = offs[i] + len(c)
	}
	operand := r.searchPatternOperand(g)
	exact := strings.ContainsRune(g.Flags, 'e')
	endsHere := func(end int) bool {
		for start := end; start >= 0; start-- {
			stretch := v[offs[start]:offs[end]]
			if exact {
				if stretch == operand {
					return true
				}
				continue
			}
			if r.matchPatternR(operand, stretch, patternInAWord) {
				return true
			}
		}
		return false
	}
	want := r.searchNth(g)
	step := 1
	if back {
		step = -1
	}
	for end := from; end >= 0 && end <= n; end += step {
		if !endsHere(end) {
			continue
		}
		if want--; want == 0 {
			return base - 1 + end
		}
	}
	return miss
}

// endSubscriptValue evaluates one end of a range that no group selected,
// reporting a failed expression the way every other subscript does.
func (r *Runner) endSubscriptValue(w *syntax.Word) (int, bool) {
	text := r.subscriptText(w)
	// No written separator, whatever the text came to: the parser has
	// already taken the pair apart at the comma the source spelled, and a
	// *third* one is refused before this, so anything left in an end arrived
	// through a substitution. See Runner.subscriptExpression (#2160).
	r.readingARangeEnd++
	n, err := r.subscriptValueAsWritten("", text)
	r.readingARangeEnd--
	if err != nil {
		r.diagf("%s\n", r.subscriptFailure(text, err))
		r.expandErr = true
		return 0, false
	}
	return n, true
}

// assignAssocElement stores through `m[k]=v` on a name whose attribute makes
// the subscript a key.
//
// Reached by two roads and written once: the ordinary keyed assignment, and a
// keyed assignment whose subscript opened with a flag group that selects
// nothing. The subscript comes off Assign.Subscript rather than off Index, so
// the group is not part of the key — the same accessor the read side uses,
// which is what keeps `m[(e)k]=Z` and `${m[(e)k]}` naming one element.
func (r *Runner) assignAssocElement(a *syntax.Assign) {
	// The key a prefix walk read in turn, where one did, rather than its
	// words expanded a second time. See interp/prefixsubscriptinturn.go.
	key, ok := r.subscriptReadAhead(a)
	if !ok {
		if key, ok = r.assocAssignKey(a.Name, a.Subscript()); !ok {
			return
		}
	}
	// A table's subscript resolves to a *key* rather than to a number, and
	// the column that traces what a subscript came to writes that key:
	// `typeset -A m; m[k$x]=v` is `m[k]=v` there. See
	// Semantics.TraceElementSubscriptIsEvaluated.
	r.resolvedSubscript(key)
	// The match a pattern on the right came to, where the option asks for
	// one. A table's key holds a single value, so a match that came to
	// several has nowhere to go and the reference refuses by name — the same
	// sentence `m[k]=(p q)` already earns. See Runner.globbedElementIsAList.
	globbed := r.globbedElementValue(a)
	if globbed.list {
		r.fatal("%s\n", Wording(r.diag().SliceOfAnAssociativeArray,
			"%[1]s: attempt to set slice of associative array", a.Name))
		return
	}
	value := r.elementValue(a, globbed)
	if r.assignmentGaveUp() {
		// A value that would not expand stores nothing — see the indexed
		// store in Runner.assign (#6579).
		return
	}
	if r.holdsTheFreezeFor(a) {
		// What the refusal leaves behind, ahead of the refusal. See
		// interp/refusedstoretrace.go.
		r.refusedTableStoreKeepsTheKey(a.Name, key)
	}
	if r.refuseTheHeldFreeze(a) {
		// A frozen table, refused at the store — the key and the value both
		// expanded. See interp/frozenorder.go.
		return
	}
	if a.Append {
		// `m[k]+=v` joins the element it names, the same operation the
		// indexed form performs on a subscript — an unset key leaves
		// nothing in front of the value. Joined through appendedValue
		// because the name's attribute decides what "joins" means:
		// `typeset -iA m; m[k]=1; m[k]+=2` is `3` in bash and ksh93.
		v, ok := r.appendedValue(a.Name, r.assocElemCurrent(a.Name, key), value)
		if !ok {
			return
		}
		value = v
	}
	r.setAssocElem(a.Name, key, value)
}

// assignFlaggedTableElement is a flag group on the left of `=` over a name the
// attribute makes a table, and the letters decide which of two things it is.
//
// Measured 2026-09-12 on zsh 5.9.2, the one shell with the construct, with
// `typeset -A m; m=(aa 1)`:
//
//	m[(r)1]=Z     `m: attempt to set slice of associative array`, 1, input ends
//	m[(k)aa]=Z    the same sentence, and so do (K), (R), (i) and (I)
//	m[(e)aa]=Z    the key `aa`, so the table holds `Z` and still one element
//	m[(e)zz]=Z    the key `zz`, so the table holds two
//	m[(r)1]+=Z    the same refusal the plain form gets
//
// So a group *selecting* over a table names several elements and no place to
// write, and the shell says so; a group selecting nothing leaves the operand
// behind it as an ordinary key. Both halves were wrong here, in opposite
// directions and both quietly: the first said the letter was not implemented
// where the shell says the **construct** is not there — the letters are
// carried, and what a table has no reading for is a search naming a place to
// write — and the second dropped the store outright, leaving `m[(e)aa]=Z` a
// silent no-op at status 0 while `${m[(e)aa]}` beside it read the key (#2288).
func (r *Runner) assignFlaggedTableElement(a *syntax.Assign) {
	e := &syntax.ParamExpr{Name: a.Name, Index: a.IndexFlags.Arg, IndexFlags: a.IndexFlags}
	if !r.flaggedTableWriteIsAKey(e, true, a.IndexFlags.Arg) {
		return
	}
	r.assignAssocElement(a)
}

// flaggedTableWriteIsAKey is the decision every road that writes through a
// table with a flag group makes, and it is one function because there is more
// than one road: the plain `m[(e)k]=Z`, and the same subscript reached through
// a reference — `n="m[(e)k]"; ${(P)n::=Z}`. Both were wrong in both directions
// until #2288, and fixing the first alone left the second saying the letter
// was not implemented where the shell names the construct.
//
// True means the operand behind the group is an ordinary key and the caller
// should store through it with whatever key function its road uses. False
// means it has been refused and nothing is to be written.
//
// endsTheLine is the assignment's road, where the refusal is fatal, against
// `unset`'s, where it is a status the builtin carries on past.
//
// operand is the group's operand where it is still a word to expand, which
// is the assignment's road: the refusal comes after it is expanded.
// Measured 2026-10-15 on zsh 5.9.2, `typeset -A h; h=(k 1)`, then
// `h[(r)$(echo SUB >&2; echo 1)]=$(echo VAL >&2)Q` writes VAL, SUB, then
// the refusal, and `h[(r)$((1/0))]=v` reports the division instead of it.
// It was refused on the letter with the operand never expanded (#6674).
func (r *Runner) flaggedTableWriteIsAKey(e *syntax.ParamExpr, endsTheLine bool, operand *syntax.Word) bool {
	search, ok := r.subscriptSearch(e)
	if !ok {
		// A letter this does not carry, refused by name already — the read
		// side's answer for the same letter, and the documented partial
		// rather than a reading of the shell's.
		if endsTheLine {
			r.fatalQuiet()
		}
		return false
	}
	if search == 0 {
		return true
	}
	if operand != nil {
		r.searchOperand(operand)
		if r.assignmentGaveUp() {
			return false
		}
	}
	r.refuseTableSliceWrite(e.Name, endsTheLine)
	return false
}

// refuseTableSliceWrite is what a search naming a place to write in a table
// draws, and it is the *construct* that is refused rather than the letter.
//
// The same sentence a whole-array subscript on the left of a table's
// assignment draws — see Diagnostics.SliceOfAnAssociativeArray and
// Runner.assignWholeArraySubscript — because the shell gives one sentence to
// both and for one reason: a subscript over a table names a key, so a
// subscript naming several elements names no place at all. One field for the
// two, rather than a second with the same words in it.
func (r *Runner) refuseTableSliceWrite(name string, endsTheLine bool) {
	msg := Wording(r.diag().SliceOfAnAssociativeArray,
		"%[1]s: attempt to set slice of associative array", name)
	if endsTheLine {
		r.fatal("%s\n", msg)
		return
	}
	r.diagf("%s\n", msg)
}

// subscriptSubst runs one of a subscript operand's command substitutions,
// through the hold that keeps it to one run for the whole expansion. See
// subscriptSubstHold.
func (r *Runner) subscriptSubst(w *syntax.Word, s syntax.Span) string {
	if v, ok := r.heldSubscriptSubst(w, s.Pos); ok {
		return v
	}
	v := r.commandSubst(r.ctx, s)
	r.holdSubscriptSubst(w, s.Pos, v)
	return v
}

// subscriptArith evaluates one of a subscript's arithmetic substitutions,
// through the hold that keeps it to one evaluation for the whole expansion.
// See subscriptSubstHold: a subscript's `$(( … ))` may move a variable, and
// evaluating it once per reader moved it once per reader.
func (r *Runner) subscriptArith(w *syntax.Word, s syntax.Span) (string, bool) {
	if v, ok := r.heldSubscriptSubst(w, s.Pos); ok {
		return v, true
	}
	// And through the brace fan's hold beside it, which is the same fact one
	// scope out: `i=0; echo {x,y,w}$((i++))` moves `i` once per name or once
	// for the word, and the columns split on which. Only a successful
	// evaluation is held, as above — a failed one has said so and the word
	// is abandoned. See braceFanHold (#4694).
	if v, ok := r.heldBraceFanWork(s.Pos); ok {
		return v, true
	}
	v, ok := r.arithSpanValue(s)
	if ok {
		r.holdSubscriptSubst(w, s.Pos, v)
		r.holdBraceFanWork(s.Pos, v)
	}
	return v, ok
}

// searchSubscriptIsSet answers `[[ -v a[(i)w] ]]`, where the subscript is a
// **search** rather than an index, and reports whether it answered at all.
//
// This is the one place the set-ness test parts company with the conditional
// expansion that otherwise decides it — see Runner.elementIsSet, whose comment
// says why every other operand shape is paramSource's. Measured 2026-09-29 on
// zsh 5.9.2 over a script file, `arr=(a b c d)`, four rows of twelve where
// `${...+SET}` and `[[ -v ... ]]` disagree:
//
//	                ${x+SET}   [[ -v x ]]
//	arr[(i)a]       SET        set
//	arr[(i)d]       SET        **unset**
//	arr[(i)x]       SET        **unset**
//	arr[(I)x]       SET        set
//	m[(i)nope]      SET        **unset**
//	m[(r)zz]        SET        **unset**
//
// Two rules, and which applies turns on what the letter names.
//
// **`(r)` and `(R)` name a value, and a table names one under every letter**,
// so the question is whether the search **matched**. Not whether it
// substituted anything: with `typeset -A m=(key val blank ”)`,
// `[[ -v 'm[(r)]' ]]` is *set* and `[[ -v 'm[(r)zz]' ]]` is unset, and both
// substitute the empty string. See assocSearchKeys.
//
// **`(i)` and `(I)` over an ordered array name an index, and that index is
// tested as a *zero-based* offset** — which is one off from the subscript it
// would be written as, and is the reference's own reading rather than a
// simplification here. Measured across four array lengths:
//
//	arr=(a b c d)   (i)a=1 set   (i)c=3 set   (i)d=4 unset   (i)x=5 unset
//	one=(z)         (i)z=1 unset              (I)q=0 set
//	six=(p…u)       (i)t=5 set                (i)u=6 unset
//	none=()         (i)z=1 unset              (I)z=0 unset
//
// So an array of four has its last element found by `(i)` and reported unset,
// while the index a *failed* backward search names — zero — is reported set.
// The base is what says this is an offset and not an ordinary subscript:
// under `setopt KSH_ARRAYS` the same array answers set for `(i)a`=0 through
// `(i)d`=3 and unset for `(i)x`=4, so the set indices are `0..len-1` in both
// bases where an ordinary subscript's range moves with the base. `arr[4]`
// alone is set in that same script, which is the row that keeps the two
// readings apart.
func (r *Runner) searchSubscriptIsSet(e *syntax.ParamExpr) (set, answered bool) {
	if e.IndexFlags == nil {
		return false, false
	}
	search, ok := r.subscriptSearch(e)
	if !ok || search == 0 {
		// Refused by name, or a group that selects nothing — the ordinary
		// reading answers, as it does for the expansion.
		return false, false
	}
	if search == 'k' || search == 'K' {
		// A lookup rather than a search — see assocKeyFlag — and already the
		// plain key question: `${m[(k)nope]}` and `[[ -v 'm[(k)nope]' ]]`
		// agree, so the ordinary reading answers.
		//
		// **Read before orderedSearchLetter and not after**, which is the
		// whole reason this is its own statement: that mapping folds `k` onto
		// `r`, so a guard below it can never fire and `[[ -v 'm[(k)key]' ]]`
		// would search the table's *values* for the text `key` and report the
		// key unset.
		return false, false
	}
	search = orderedSearchLetter(search)
	if a, isAssoc := r.assocFor(e.Name); isAssoc {
		return len(r.assocSearchKeys(e, a, e.IndexFlags, search)) > 0, true
	}
	elems, scalar, held := r.subscriptTarget(e)
	if !held || scalar {
		// A scalar has no elements to name whatever the subscript does with
		// its characters, which Runner.scalarHasNoElements has already
		// answered, and a name holding nothing is unset under either reading.
		return false, false
	}
	at := r.searchIndex(e.IndexFlags, search, subscriptSource{name: e.Name, elems: elems})
	if search == 'i' || search == 'I' {
		return at >= 0 && at < len(elems), true
	}
	pos := at - r.arrayBase()
	return pos >= 0 && pos < len(elems), true
}
