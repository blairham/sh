// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"
	"unicode/utf8"
)

// The pattern operators one shell keeps behind an option of its own —
// [ExtendedPatternOperators] — and which are ordinary text without it.
//
// docs/spec/grammar/patterns.md records the measurements. Four constructs,
// and they are separate because their precedence differs:
//
//	pat1~pat2   the exclusion: pat1, minus anything pat2 also matches
//	^pat        the negation: anything the rest of this branch does not match
//	item#       the closure: zero or more of the item in front of it
//	(#…)        a flag group, which changes how the rest of the branch reads
//
// The exclusion binds loosest — measured, `(a*~*b*|zz)` matches `zz`, so a
// `|` separates whole exclusions rather than the other way round — and a
// closure binds to exactly the one item in front of it.
//
// Nothing here is reached with the option off, and that is the measurement
// that makes the option necessary rather than a formality: with it off the
// same characters are literal, so `[[ 'a#' == a# ]]` matches and `[[ aaa ==
// a# ]]` does not, which is the opposite of both answers with it on.

// caseFolding is the case comparison a `(#i)`, `(#I)` or `(#l)` flag asks for.
//
// It is separate from [patternOpts.fold], which is the run-time option
// (`nocasematch` and its kin), because the two reach different parts of a
// pattern. Measured on zsh 5.9.2, 2026-09-07, with `extendedglob` on:
//
//	[[ ABC == (#i)abc ]]            matches — a literal folds
//	[[ B == (#i)\b ]]               matches — an escaped literal folds too
//	[[ ABC == (#i)[abc][abc][abc] ]]  does not — a bracket does not fold
//	[[ ABC == (#i)[[:lower:]]## ]]    does not — nor does a character class
//
// so a flag that folded everything would match two patterns real zsh
// refuses. The option folds brackets and classes as well, which is why it
// stays where it was.
type caseFolding int

const (
	// caseExact compares letters as they stand.
	caseExact caseFolding = iota
	// caseEither is `(#i)`: a letter in the pattern matches either case.
	caseEither
	// caseLowerEither is `(#l)`: a *lowercase* letter in the pattern matches
	// either case, and an uppercase one matches only itself. Measured:
	// `[[ ABC == (#l)abc ]]` matches and `[[ abc == (#l)ABC ]]` does not.
	caseLowerEither
)

// patternAnchor is a zero-width assertion a flag group carries instead of an
// option: it consumes no subject and asks only where the match is standing.
//
// It is a separate result from [applyPatternFlags]'s options because the two
// answers have different lifetimes. An option holds for the rest of the
// branch; an assertion is decided once, where the group stands, and settles
// that branch either way.
type patternAnchor int

const (
	// anchorNone is a flag group that is not one of the two anchors.
	anchorNone patternAnchor = iota
	// anchorStart is `(#s)`: the position is the start of the subject.
	anchorStart
	// anchorEnd is `(#e)`: the position is the end of the subject.
	anchorEnd
)

// anchorPatternFlagLetters are the two flags that are assertions rather than
// options.
const anchorPatternFlagLetters = "se"

// anchorPatternFlag reads a flag group that is one of the two anchors.
//
// Each stands **alone** in its group, which is measured rather than a
// simplification: on zsh 5.9.2 with `extendedglob` on, `(#is)`, `(#si)`,
// `(#se)` and `(#ss)` are every one of them `bad pattern`, where the same
// letters written as two groups — `(#i)(#s)` — are not. That is why this
// compares the whole body instead of scanning it for a letter, and why
// classifyPatternFlags calls a mixed group bad rather than unimplemented.
func anchorPatternFlag(body string) patternAnchor {
	switch body {
	case "s":
		return anchorStart
	case "e":
		return anchorEnd
	}
	return anchorNone
}

// holds reports whether the assertion is true at offset at of the subject.
//
// Neither is ever an error where it stands, and that too is measured:
// `[[ ab == a(#s)b ]]` and `[[ ab == a(#e)b ]]` both simply fail to match,
// with status 1 rather than the 2 a bad pattern earns. An anchor in the
// middle of a branch is a match that cannot happen, not a pattern that
// cannot be read — which is what makes `(a|(#s))b` and `*(#s)ab` match `ab`
// by way of the branch that does not need it.
func (a patternAnchor) holds(at int, o patternOpts) bool {
	switch a {
	case anchorStart:
		return at == 0
	case anchorEnd:
		return at == o.where.total
	}
	return true
}

// eqPatternByte compares one byte of a pattern with one byte of the subject,
// honoring both the option and the flag.
//
// The two sides are not interchangeable — `(#l)` asks about the *pattern's*
// letter — which is why this takes them named rather than as a pair.
func (o *patternOpts) eqPatternByte(pat, sub byte) bool {
	if eqByte(pat, sub, o.fold) {
		return true
	}
	switch o.litFold {
	case caseEither:
		return swapCase(pat) == sub
	case caseLowerEither:
		return pat >= 'a' && pat <= 'z' && swapCase(pat) == sub
	}
	return false
}

// eqPatternHere compares the character at the front of a pattern with the one
// at the front of a subject, and reports how many bytes of each it consumed.
//
// Two widths rather than one because a fold that reaches past ASCII can put
// characters of different lengths on the two sides — the pattern `s` against
// a subject `ſ` is one byte against two — and because a pattern character and
// a subject character are the same length only when neither folds.
//
// The byte path is not an optimization of the wide one, it is the other
// answer: with the fold narrowed to ASCII a multi-byte character is a run of
// bytes and its two cases are different runs, which is what makes
// `[[ ÉTÉ == été ]]` a miss under `LC_ALL=C`. chars is read beside foldWide
// because a character is what a wide fold swaps: where the matcher counts
// bytes, a `?` passes over one of them and a literal must too, and a fold
// that consumed a whole character would be walking the subject by two
// different measures at once. The two answers come from the same locale and
// part company only in a single-byte locale that is not `C`, which folds by
// a table this matcher has not got either way.
//
// It is also where the flag folds
// — `(#i)` and `(#l)` — live, which this implementation has never taken past
// ASCII and which no dialect can reach with foldWide on: the option that sets
// foldWide and the extended glob that spells the flags belong to different
// shells.
//
// An undecodable byte falls back to the byte comparison rather than folding a
// replacement character, because two *different* bad bytes both decode to
// U+FFFD and comparing those would call them equal — which would make
// `[[ É == \é ]]` match, since the escape splits the pattern's character in
// half and leaves the second byte to be matched on its own.
//
// Where the units are characters, a unit is compared with a unit: a byte that
// begins no character stands for itself and is never the first byte of a
// character the subject holds. Measured 2026-10-02 on zsh 5.9.2 under
// `LC_ALL=en_US.UTF-8`: `[[ é == $'\xc3'* ]]`, `[[ é == *$'\xc3'* ]]` and
// `[[ é == $'\xc3'? ]]` are all false, and `x=$'\xc3a'; [[ $x == $'\xc3'* ]]`
// is true (#5153).
func (o *patternOpts) eqPatternHere(pat, sub string) (pw, sw int, ok bool) {
	if !o.chars || (pat[0] < utf8.RuneSelf && sub[0] < utf8.RuneSelf) {
		return 1, 1, o.eqPatternByte(pat[0], sub[0])
	}
	pr, pn := utf8.DecodeRuneInString(pat)
	sr, sn := utf8.DecodeRuneInString(sub)
	pBad, sBad := pr == utf8.RuneError && pn == 1, sr == utf8.RuneError && sn == 1
	switch {
	case pBad && sBad:
		return 1, 1, o.eqPatternByte(pat[0], sub[0])
	case pBad || sBad:
		// A byte that begins no character against a character: never the
		// same unit, whatever their first bytes are.
		return pn, sn, false
	case o.foldWide:
		return pn, sn, eqRuneFolded(pr, sr)
	}
	// Whole, though stepping a byte at a time arrives at the same answer —
	// the continuation bytes that follow are lone bytes on both sides and
	// compare as the case above does — so a mutant doing that survives by
	// design.
	return pn, sn, pat[:pn] == sub[:sn]
}

// splitPatternFlags peels a `(#…)` flag group off the front of p.
//
// The body is what stands between `(#` and the `)` that closes it, and is
// empty for `(#)` — which is a group that says nothing and is measured to
// match: `[[ abc == (#)abc ]]` is true.
func splitPatternFlags(p string, emptyCompiles bool) (body, rest string, ok bool) {
	if !strings.HasPrefix(p, "(#") {
		return "", "", false
	}
	end, found := closingParen(p, emptyCompiles)
	if !found {
		return "", "", false
	}
	return p[2:end], p[end+1:], true
}

// applyPatternFlags folds a flag group's letters into the options.
//
// unknown is the first letter this matcher does not answer, and is 0 when
// every letter was taken. The letters that *are* answered are the three that
// only change how a literal compares, which is the whole of what a flag can
// do without the matcher knowing where it is in the subject — the rest
// (`(#b)`, `(#s)`, `(#a1)` and their kin) need a position and are refused by
// name rather than dropped.
func applyPatternFlags(body string, o patternOpts) (patternOpts, byte) {
	for i := range len(body) {
		switch body[i] {
		case 'i':
			o.litFold = caseEither
		case 'I':
			o.litFold = caseExact
		case 'l':
			o.litFold = caseLowerEither
		case 'b', 'B', 'm', 'M':
			// The reporting flags. They change nothing about *how* a
			// pattern matches, only about what a successful match writes
			// down, so the matcher steps over them and planCaptures is
			// where they are read.
		default:
			return o, body[i]
		}
	}
	return o, 0
}

// splitExclusion peels the `~` exclusions off a pattern branch.
//
// left is what has to match and rights are the patterns that must not, so
// `a*~*b*~*d` is `a*` with two things taken out of it — measured, all three
// are compared against the whole subject rather than against each other.
//
// A `~` with nothing after it is not an operator. Measured: `[[ 'a~' == a~ ]]`
// matches and `[[ ab == a~ ]]` does not, so a trailing tilde is the character
// itself. The same is true of one with nothing in front of it, which is what
// keeps a `~` that survived tilde expansion from turning the word inside out.
func splitExclusion(p string, o *patternOpts) (left string, rights []string, ok bool) {
	if !o.extended {
		return "", nil, false
	}
	if w := o.where; w != nil && w.ready && (w.noTilde || w.noBareTilde) {
		// The whole pattern has no `~` in it, so this piece of it has none
		// either and the scan below would walk every byte to learn that.
		// See matchWhere.noTilde: this is the prescan #1398 found doing the
		// most work for nothing.
		return "", nil, false
	}
	var cuts []int
	depth := 0
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
		case '[':
			i = skipBracket(p, i, o.emptyBracket)
		case '~':
			if depth == 0 {
				cuts = append(cuts, i)
			}
		}
	}
	if len(cuts) == 0 {
		return "", nil, false
	}
	left = p[:cuts[0]]
	// No side may be empty, and the trailing one is the side a pattern can
	// actually reach. The leading check is kept for symmetry and is dead:
	// a pattern beginning with `~` is taken by tilde expansion before it is
	// a pattern, `${~p}` included — measured, `p='~a'; [[ x == ${~p} ]]` is
	// `no such user or named directory: a` — so no probe reaches it and
	// mutation testing is what said so.
	if left == "" {
		return "", nil, false
	}
	for k, c := range cuts {
		end := len(p)
		if k+1 < len(cuts) {
			end = cuts[k+1]
		}
		part := p[c+1 : end]
		if part == "" {
			return "", nil, false
		}
		rights = append(rights, part)
	}
	return left, rights, true
}

// bracketEnd is the offset of the `]` that closes the bracket expression
// starting at i, so a scan over a pattern can step over one whole.
//
// A `[:class:]` inside is stepped over whole, because its own `]` does not
// end the expression. That is what a closure over a class needs and is where
// this was wrong: `[[:space:]]##` ended the item at the class's `]`, leaving
// `[[:space:]` as the thing to repeat and `]##` behind it — so nothing read
// the closure at all, the bracket matched exactly one character, and the
// trailing `#` became a literal. Measured on zsh 5.9.2, 2026-09-07, with
// `extendedglob` on:
//
//	v="  x";  ${v##[[:space:]]##}    x     ours was " x"
//	v="  x  "; ${v%%[[:space:]]##}   "  x" ours was "  x "
//	v=abX;    ${v##[[:alpha:]]##}    ""    ours was "bX"
//	v=abX;    ${v##[[:alpha:]]#}     ""    ours was "abX" — a literal `#`
//	v=abX;    ${v##[[:alpha:]](#c2)} X     ours was "abX" — the count too
//
// A range and an enumeration were unaffected, which is what said the fault
// was here rather than in the closure: `[a-z]##` and `[ab]##` and `?##` all
// quantified correctly, because none of them has an inner `]` (#1409).
//
// **A global substitution cannot see any of this**, and that is worth the
// line it costs: `//` re-applies its pattern until nothing matches, so
// matching one character at a time still removes the whole run.
// `v="  x"; ${v//[[:space:]]##/}` was `x` — agreeing with real zsh — with
// the bug fully present. The rows above are the longest-match operators and
// an anchored replacement, where the extent of one match is observable
// exactly once.
//
// Only `[:class:]` is stepped over. `[=a=]` and `[.a.]` are not, because
// that shell does not read them either: measured, `v=aab; ${v##[[=a=]]##}`
// is `aab` there, which is the bracket ending at the first `]` and the rest
// standing as text — the same answer this scan already gives.
// skipBracket steps a pattern walker past the bracket expression opening at
// i, answering the index of its closing `]` — or i itself where nothing
// closes it, since an unterminated `[` is not a bracket expression and its
// text is ordinary.
//
// It exists so that the scans that walk a pattern counting parentheses —
// [topAlternatives], [splitExclusion], [alternativesAt], [closingParen],
// [groupEndsAt] and [groupAlternatives] — cannot disagree about where a
// bracket ends, and so that a seventh added tomorrow has one line to write
// rather than a rule to remember. Two of the six had it inline and four were
// missing it, which is exactly the shape of #3075: a `|`, a `(` or a `)`
// between two members of a bracket is a member, and a walker that does not
// know it splits the alternation in the wrong place or never finds the
// group's end.
//
// [closesGroup] is the one scan of that family deliberately left alone, and
// its own comment says why.
//
// The scan itself is [bracketEnd], which is the matcher's own, so a walker
// and the matcher cannot read the same text two ways.
func skipBracket(p string, i int, emptyCompiles bool) int {
	if end, ok := bracketEnd(p, i, emptyCompiles); ok {
		return end
	}
	return i
}

func bracketEnd(p string, i int, emptyCompiles bool) (int, bool) {
	j := i + 1
	if j < len(p) && (p[j] == '!' || p[j] == '^') {
		j++
	}
	if j < len(p) && p[j] == ']' {
		if emptyCompiles && !memberReadingCloses(p, i) {
			// Nothing later closes it, and in this dialect that makes the
			// `]` the terminator rather than a member — so the expression
			// is `[]`, `[!]` or `[^]` and it ends here. See
			// Semantics.EmptyBracketExpressionCompiles.
			return j, true
		}
		j++
	}
	for ; j < len(p); j++ {
		if p[j] == '\\' {
			// A backslash protects the character behind it, so the `]` of a
			// `\]` is a member and does not close the expression. The loop's
			// own increment carries past the protected byte.
			//
			// [closesBracket] in glob.go has always done this and this scan
			// never did, which is the whole of #4212: the two helpers answer
			// the same question and disagreed on `[\]~#]`. bracketEnd
			// stopped at the `]` of the `\]`, so [splitExclusion] saw the
			// `~` behind it standing at top level, cut the pattern into
			// `[\]` and `#]`, and [scanExtendedPattern] reached a `#` with
			// nothing closable in front of it and called the pattern bad.
			// zsh-autosuggestions writes exactly that bracket, so every
			// keystroke printed `bad pattern` (#4212).
			//
			// Not a dialect question, though [Semantics.BracketEscape] is
			// one. Two of its three readings protect the member outright,
			// and the third — BusyBox ash's, where the backslash is only an
			// ordinary member — has no `(#…)` flags, no groups and no `~`
			// exclusion, so no walker in this family runs over one of its
			// patterns. The matcher is where that axis is read, and
			// [matchBracket] reads it there unchanged.
			j++
			continue
		}
		if end, ok := classEnd(p, j); ok {
			// Past the whole `[:class:]`; the loop's own increment then
			// carries on from the character after it.
			j = end
			continue
		}
		if p[j] == ']' {
			return j, true
		}
	}
	return 0, false
}

// classEnd is the offset of the last byte of the `[:class:]` standing at j,
// and reports false where no complete one does.
//
// A `[:` with no `:]` after it is not a class and is left to be read as the
// ordinary characters it is, which is the same choice matchBracket makes at
// the same text.
func classEnd(p string, j int) (int, bool) {
	if !strings.HasPrefix(p[j:], "[:") {
		return 0, false
	}
	// After the opening `[:`, so its own colon cannot close it: `[[:]` is a
	// bracket holding `[` and `:` and not a class with an empty name.
	// matchBracket makes the same choice at the same text, and both are
	// measured — see the note there.
	k := strings.Index(p[j+2:], ":]")
	if k < 0 {
		return 0, false
	}
	return j + 2 + k + 1, true
}

// splitClosableItem peels the one item a closure could repeat.
//
// A closure binds to exactly one item and never to a run of them — measured,
// `[[ abbb == ab# ]]` matches where `[[ abab == ab# ]]` does not — so what
// counts as an item is the whole of the operator's reach: a group, a bracket
// expression, an escaped character, a `?`, a numeric range, or one ordinary
// character.
//
// A `*` is not one. Real zsh calls `*#` a bad pattern rather than repeating
// the star, so it is left out here and reported by the scan instead — which
// makes the guard below dead in both callers, since each answers a `*` before
// it asks. It is kept because it is what the sentence above says, and
// mutation testing is what established that nothing can kill it.
func splitClosableItem(p string, pp int, o *patternOpts) (item, rest string, ok bool) {
	if p == "" || p[0] == '*' {
		return "", "", false
	}
	if _, _, after, found := splitGroup(p, pp, o); found {
		return p[:len(p)-len(after)], after, true
	}
	if _, _, after, found := splitNumericRange(p, o); found {
		return p[:len(p)-len(after)], after, true
	}
	switch p[0] {
	case '[':
		if end, found := bracketEndAt(o, p, 0, pp); found {
			return p[:end+1], p[end+1:], true
		}
	case '\\':
		if len(p) > 1 {
			return p[:2], p[2:], true
		}
	}
	w := o.unitWidth(p)
	return p[:w], p[w:], true
}

// unboundedRepeat is the upper bound a closure with no maximum has.
const unboundedRepeat = -1

// closureBounds reads a closure operator standing where p begins.
//
// Three spellings, all measured: `#` is zero or more, `##` is one or more,
// and `(#c2,4)` is a count with either side optional — `(#c3)` is exactly
// three, `(#c2,)` is two or more, `(#c,3)` is at most three, and `(#c,)` is
// the same as `#`.
func closureBounds(p string, o *patternOpts) (lo, hi int, rest string, ok bool) {
	// Dead, like the star guard above: every caller is already inside a
	// branch the option opened. Kept so the function answers for itself.
	if !o.extended {
		return 0, 0, "", false
	}
	if strings.HasPrefix(p, "##") {
		return 1, unboundedRepeat, p[2:], true
	}
	if strings.HasPrefix(p, "#") {
		return 0, unboundedRepeat, p[1:], true
	}
	body, after, found := splitPatternFlags(p, o.emptyBracket)
	if !found || !strings.HasPrefix(body, "c") {
		return 0, 0, "", false
	}
	spec := body[1:]
	from, to, cok := readCountSpec(spec)
	if !cok {
		return 0, 0, "", false
	}
	return from, to, after, true
}

// readCountSpec reads the `2,4` of a `(#c2,4)`.
func readCountSpec(spec string) (lo, hi int, ok bool) {
	before, after, comma := strings.Cut(spec, ",")
	lo, ok = readCount(before, 0)
	if !ok {
		return 0, 0, false
	}
	if !comma {
		return lo, lo, true
	}
	hi, ok = readCount(after, unboundedRepeat)
	if !ok {
		return 0, 0, false
	}
	return lo, hi, true
}

// readCount reads one side of a count, answering empty with the default.
func readCount(s string, empty int) (int, bool) {
	if s == "" {
		return empty, true
	}
	n := 0
	for i := range len(s) {
		if !isDigit(s[i]) {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
		if n > 1<<20 {
			return 0, false
		}
	}
	return n, true
}

// matchRepeat matches a closure — between lo and hi repetitions of item —
// and then whatever follows it.
//
// Every count in range is tried against every split of the subject, because
// only what comes after can say where the run ends: `a#ab` against `aab`
// needs the closure to stop one character early. A repetition always consumes
// at least one unit, which is what makes the recursion terminate for an item
// that can match nothing.
//
// The splits tried stop where the item's own reach does — patternReach says
// why that is sound, and #1575 is what it cost not to. One repetition of a
// single space cannot cover half a megabyte, and asking whether it does, at
// every split, for every prefix a trim tries, is the whole of that bug.
func matchRepeat(item string, ip, lo, hi int, after string, ap int, s string, at int, o patternOpts) bool {
	return repeatFrom(item, ip, 0, lo, hi, after, ap, s, at, o)
}

// **One more repetition is tried before stopping, and that order is the
// behavior rather than an implementation detail.** A closure is greedy: it
// takes as many repetitions as it can and leaves the rest to what follows.
// Stopping first would answer the same question for a plain `[[ ]]` — a match
// either exists or it does not, whichever end of the subject the run claims —
// and a different one for `(#b)`, where what the run left behind is written
// into `$match` for a script to read. Measured against zsh 5.9.2: `x#(*)`
// over `xx93` reports `93`, so the closure took both `x`s; stopping first
// reports the whole `xx93` and the capture is wrong while the match is right.
// #2513 is what that cost — a theme file parsed into values that each kept a
// leading blank.
func repeatFrom(item string, ip, k, lo, hi int, after string, ap int, s string, at int, o patternOpts) bool {
	if hi == unboundedRepeat || k < hi {
		ceiling := splitCeiling(item, s, ip, &o)
		for i := ceiling; i > 0; i = o.unitBefore(s, i) {
			mark := o.where.caps.mark()
			if !matchHere(item, s[:i], ip, at, o) {
				o.where.caps.rollback(mark)
				continue
			}
			if repeatFrom(item, ip, k+1, lo, hi, after, ap, s[i:], at+i, o) {
				return true
			}
			o.where.caps.rollback(mark)
		}
	}
	mark := o.where.caps.mark()
	if k >= lo && matchHere(after, s, ap, at, o) {
		return true
	}
	o.where.caps.rollback(mark)
	return false
}

// patternFault is a construct in a pattern this matcher will not answer.
//
// It is found before matching rather than during it, and that is deliberate:
// the matcher recurses, backtracks and tries branches that are never taken,
// so a refusal raised from inside it would fire for a `(#b)` down an arm the
// subject never reached. Reading the pattern once says the same thing at the
// same place every time.
type patternFault struct {
	// flag is the letter of a `(#…)` flag this matcher does not implement,
	// or 0 when the fault is not a flag.
	flag byte
	// bad marks a pattern the shell itself rejects, whatever we implement.
	bad bool
}

// implementedPatternFlags are the flag letters that change how a literal
// compares, and which this matcher answers wherever they stand in a group.
//
// The two anchors are answered too and are deliberately not here: `(#s)` and
// `(#e)` are assertions rather than options, they may not share a group, and
// anchorPatternFlag is what reads them.
//
// The rest of the family — `(#b)`, `(#B)`, `(#m)`, `(#M)`, `(#a1)` — needs
// more than the position: it has to *report* one, into `$match`, `$mbegin`,
// `$mend` and their scalar kin. Each is still refused by name, because a flag
// that quietly did nothing would leave those reading as "the group matched
// nothing" rather than as "this shell does not do backreferences".
const implementedPatternFlags = "iIlbBmM"

// knownPatternFlags are the letters the shell itself has, so that a refusal
// can tell "this shell does not do that yet" apart from "no shell does".
//
// Measured on zsh 5.9.2, 2026-09-07, by asking `[[ abc == (#X)abc ]]` of all
// 52 letters with `extendedglob` on: twelve are taken bare, and `a` and `c`
// are taken only with a number after them — `(#a)` and `(#c)` are both `bad
// pattern` where `(#a1)` and `(#c1)` are not. Everything else is rejected.
const knownPatternFlags = "bBeilmqsuIMU"

// numberedPatternFlags are the two that are a letter *and* a number: `(#a1)`
// is approximate matching within one error and `(#c2,4)` is a count.
const numberedPatternFlags = "ac"

// classifyPatternFlags reads a flag group and says what is wrong with it.
//
// found is false for a group this matcher answers in full.
func classifyPatternFlags(body string) (patternFault, bool) {
	if anchorPatternFlag(body) != anchorNone {
		return patternFault{}, false
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		if strings.IndexByte(implementedPatternFlags, c) >= 0 {
			continue
		}
		digits := 0
		for i+1+digits < len(body) && (isDigit(body[i+1+digits]) || body[i+1+digits] == ',') {
			digits++
		}
		switch {
		case strings.IndexByte(anchorPatternFlagLetters, c) >= 0:
			// An anchor sharing its group with anything at all, since the
			// check above took the two groups that are one alone. The shell
			// rejects the pattern rather than reading the letters — see
			// anchorPatternFlag.
			return patternFault{bad: true}, true
		case strings.IndexByte(numberedPatternFlags, c) >= 0 && digits > 0:
			return patternFault{flag: c}, true
		case strings.IndexByte(knownPatternFlags, c) >= 0:
			return patternFault{flag: c}, true
		}
		// A letter no shell in the panel has: the pattern is not a pattern.
		return patternFault{bad: true}, true
	}
	return patternFault{}, false
}

// scanExtendedPattern reads a pattern the way the matcher will and reports
// the first construct that would not be answered.
func scanExtendedPattern(p string, o patternOpts) (patternFault, bool) {
	if left, rights, ok := splitExclusion(p, &o); ok {
		for _, part := range append([]string{left}, rights...) {
			if f, found := scanExtendedPattern(part, o); found {
				return f, true
			}
		}
		return patternFault{}, false
	}
	// closable says the text just read is something a closure could repeat.
	// A closure needs one, and everything that reaches here without one is a
	// bad pattern: `*#`, `a###b`, a bare `(#c3)`, and a `#` at the front of
	// a pattern. The last is measured through the only route that gets an
	// unescaped one to the matcher — `p="#foo"; [[ "#foo" == ${~p} ]]` is
	// `bad pattern: #foo` in real zsh, where the same pattern written as
	// `$p` matches, because an expansion's characters are not operators.
	closable := false
	for p != "" {
		if p[0] == '^' {
			p, closable = p[1:], false
			continue
		}
		if body, rest, ok := splitPatternFlags(p, o.emptyBracket); ok {
			if _, _, isCount := countClosure(body); isCount {
				if !closable {
					return patternFault{bad: true}, true
				}
				p, closable = rest, false
				continue
			}
			if f, bad := classifyPatternFlags(body); bad {
				return f, true
			}
			p, closable = rest, false
			continue
		}
		if p[0] == '#' {
			if !closable {
				return patternFault{bad: true}, true
			}
			n := 1
			if strings.HasPrefix(p, "##") {
				n = 2
			}
			if len(p) > n && p[n] == '#' {
				return patternFault{bad: true}, true
			}
			p, closable = p[n:], false
			continue
		}
		if p[0] == '*' {
			if len(p) > 1 && p[1] == '#' {
				// A star is not an item, so there is nothing to repeat.
				return patternFault{bad: true}, true
			}
			p, closable = p[1:], false
			continue
		}
		item, rest, ok := splitClosableItem(p, -1, &o)
		if !ok {
			break
		}
		if body, _, _, isGroup := splitGroup(item, -1, &o); isGroup {
			for _, arm := range alternatives(body, o.emptyBracket) {
				if f, found := scanExtendedPattern(arm, o); found {
					return f, true
				}
			}
		}
		p, closable = rest, true
	}
	return patternFault{}, false
}

// countClosure reads a `(#c…)` body, which is a closure wearing a flag
// group's spelling rather than a flag.
func countClosure(body string) (lo, hi int, ok bool) {
	if !strings.HasPrefix(body, "c") {
		return 0, 0, false
	}
	return readCountSpec(body[1:])
}

// planCapturesFor is planCaptures where the pattern could have a flag group
// at all, and the empty plan where it plainly could not.
func planCapturesFor(pattern string, o patternOpts) capturePlan {
	if !hasPatternFlagGroup(pattern) {
		return capturePlan{}
	}
	return planCaptures(pattern, o)
}

// extendedPatternOpts fills in the extended-operator answers for one pattern,
// and refuses one holding a construct this matcher does not implement.
//
// badStatus is what the shell exits with where the *shell* rejects the
// pattern, which is a per-surface answer rather than one number: measured on
// zsh 5.9.2, `[[ x == (#Z)a ]]` exits 2, the same pattern in a `case` exits
// 0, and in `${x#…}` or against the filesystem it exits 1. All four abandon
// the script rather than failing the match.
//
// A construct the shell has and we do not is our own refusal and not zsh's,
// so it is worded as one and exits 1 wherever it stands. Reporting it is the
// whole point of this function: a `(#b)` that was quietly dropped would leave
// `$match[1]` empty, which reads as "the group matched nothing" rather than
// as "this shell does not do backreferences".
func (r *Runner) extendedPatternOpts(o patternOpts, pattern string, badStatus int) patternOpts {
	return r.extendedPatternOptsIn(o, scanText(pattern), badStatus, nil)
}

// whereIn is a matchWhere holding plan, built in buf where the caller lent
// one and allocated where it did not.
func whereIn(buf *matchWhere, plan capturePlan) *matchWhere {
	if buf == nil {
		return &matchWhere{plan: plan}
	}
	*buf = matchWhere{plan: plan}
	return buf
}

// extendedPatternOptsIn is extendedPatternOpts for a pattern whose family the
// caller may already hold, which is then not looked up again. buf, where it
// is not nil, is where the matchWhere is built rather than allocated.
func (r *Runner) extendedPatternOptsIn(o patternOpts, t patternText, badStatus int, buf *matchWhere) patternOpts {
	pattern := t.p
	if !r.MatchOption(ExtendedPatternOperators) {
		return o
	}
	o.extended = true
	// A pattern the scan found nothing wrong with is one it will find
	// nothing wrong with under the same reading next time, and its plan is
	// the same plan: both are readings of the text. Kept per pattern and
	// reading, as the program is, because a loop asks again every time
	// round (#6380). A pattern with something wrong in it is not kept — it
	// is refused once and the script goes no further.
	var e *programEntry
	if patternFactsCached {
		rd := readingOf(&o)
		if t.fam != nil {
			e = programs.entryIn(t.fam, &rd)
		} else {
			e = programs.entry(pattern, &rd)
		}
		if plan := e.plan.Load(); plan != nil {
			o.where = whereIn(buf, *plan)
			return o
		}
	}
	f, found := scanExtendedPattern(pattern, o)
	switch {
	case !found:
		plan := planCapturesFor(pattern, o)
		if e != nil {
			e.plan.Store(&plan)
		}
		o.where = whereIn(buf, plan)
		return o
	case f.bad:
		r.fatalPattern(pattern, badStatus)
	default:
		r.diagf("%s: the (#%c) pattern flag is not implemented\n", pattern, f.flag)
		r.status = 1
		r.stopTheShell()
	}
	return o
}
