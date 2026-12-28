// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"errors"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/blairham/sh/internal/charset"
	"github.com/blairham/sh/syntax"
)

// expandWord turns one word into zero or more fields.
//
// It follows the ordering in docs/spec/grammar/expansion.md, as far as this
// slice goes: parameter expansion, then field splitting of the *unquoted*
// results only. Pathname expansion and quote removal beyond what the lexer
// already did are not here yet.
//
// A word is a sequence of spans rather than a string precisely so this stage
// can tell which parts were quoted. Splitting applies only to the unquoted
// ones, which is why a"b c"d is one field and $x with a space in it is two.
func (r *Runner) expandWord(w *syntax.Word) []string {
	return r.globFields(r.expandWordEscaped(w))
}

// expandWordEscaped is expandWord stopped one stage early: the fields are
// built, and each one still carries the marks saying which of its
// metacharacters were quoted. Pathname expansion has not run.
//
// It exists because a word can be expanded *inside* another word — the
// operand of `${x-word}` is the case that matters — and a nested word that
// globs on its own is wrong twice over. It matches against the filesystem
// with only its own text in hand, so `X${u:-[a-b]}y` matched `[a-b]` where
// every shell in the panel matches `X[a-b]y`; and it comes back unescaped,
// so the quoting inside it is gone by the time the enclosing word globs and
// `${u:-"X[a-b]y"}` was a pattern where all six read it as text (#1500).
//
// Handing the marked fields back instead lets the enclosing word do what it
// does with every other field: one match, at the end, over the whole thing.
func (r *Runner) expandWordEscaped(w *syntax.Word) []string {
	if w == nil {
		return nil
	}
	if lit, ok := r.plainLiteralWord(w); ok {
		return r.plainLiteralFields([]string{lit})
	}
	if v, ok := r.plainParamWord(w); ok {
		return r.plainLiteralFields([]string{v})
	}
	// Brace expansion comes first and can turn one word into several, so it
	// wraps the rest rather than being a stage inside it. One word back can
	// still be an expansion — `{1..1}` is `1`, and a range whose honored
	// step sign points away from the far endpoint holds one element — so
	// the test is whether the word changed, not whether it multiplied.
	// The run-time switch is read before the axis rather than beside it,
	// because the two answer different questions: this shell has braces
	// (the dialect's) and this script asked for them to stop (`set +B`).
	// Reading it first is also what keeps a turned-off expansion silent —
	// an unanswered range axis inside a brace nobody is going to expand is
	// not a disagreement worth refusing a script over.
	// A word with no `{` in it anywhere is asked nothing and expanded by
	// nobody: the scan finds no brace, so braceExpand returns the word it was
	// given, in a slice built to hold exactly that one word, and every test
	// below is false. Skipping it is behavior-preserving rather than a
	// shortcut past the axis — a scan that finds no brace also asks no
	// question, so there is no answer being stepped over — and it is worth
	// doing because the slice was a fifth of the allocations in the gate's
	// workload (#1403), which has no brace in it.
	if r.shFileExpansion {
		// `=` before the braces and every other expansion, in the order
		// the option names. See Runner.SetShFileExpansion.
		w = r.expandEquals(w)
	}
	_, hasBrace := findBraceFrom(w.Spans, cursor{0, 0})
	if hasBrace && r.braceFieldsFirst(w) {
		// The other reading: the word is expanded once with its braces as
		// inert text, and the braces are found in the fields that came out.
		// See interp/bracefields.go.
		return r.expandFieldsThenBraces(w)
	}
	if r.braceScanMayReadProducedText(w) && !holdsPidBrace(w.Spans) {
		// A word whose braces the script never wrote, in the column that
		// reads the ones a value holds: `e='{a,b}'; echo $e` is `a b` there.
		//
		// And a word that *does* hold one the script wrote, where what it
		// wrote could not expand on its own. braceFieldsFirst declines those
		// — `braceGroupCouldExpand` is what keeps `echo {a}` and `echo x{}y`
		// from asking anybody anything — and declining them here as well left
		// the word on the road where an expansion is still an unexpanded
		// span, so a brace it was about to produce could not be seen at all:
		// `e='{'; f ${e}a,{}b,c}` is `[a] [{}b] [c]` in ksh93u+ and was the
		// one field `{a,{}b,c}` here, the failed `{}` the script wrote
		// hiding the `{` the value supplied. Nothing is asked by coming
		// here: this branch is reached only by a vector that has already
		// answered BraceScanReadsProducedText, and the refusal surface
		// braceGroupCouldExpand guards belongs to the vectors that have not.
		//
		// `$${a,b}` still stays behind, for braceFieldsFirst's reason: its
		// outer pair is a note on the span rather than text, and a field
		// rebuilt from bytes has nowhere to keep it.
		return r.expandFieldsThenBraces(w)
	}
	if hasBrace {
		// A range in plain text comes to its strings and nothing more, and
		// is never built as words at all. See braceRangeStrings (#6359).
		if fields, ok := r.braceRangeStrings(w); ok {
			return fields
		}
		if words := r.braceExpand(w); !r.noBraceExpand &&
			(len(words) > 1 || len(words) == 1 && words[0] != w) &&
			r.ask(r.sem().BraceExpansion, "brace expansion") {
			var out []string
			// Through eachBraceName, which decides once whether the names
			// share the word's expansions or each repeat them, and stops the
			// fan at the first failure. The redirection target's road goes
			// through the same helper: the doubling was in the fan and not
			// in either caller. See braceFanHold (#4694).
			r.eachBraceName(words, func(bw *syntax.Word) {
				// And armed as a brace *name*, for the one question that
				// is about where the word came from rather than about
				// what is in it. See interp/braceemptyalt.go.
				r.braceName = true
				out = append(out, r.expandOneWordFields(bw)...)
				r.braceName = false
			})
			return out
		}
	}
	return r.expandOneWordFields(w)
}

// inWord records the word being expanded and returns the undo, so a
// diagnostic raised inside it can name the text the expansion sits in.
//
// It has to be put back rather than cleared: an expansion's operand is a word
// of its own — `${u:-${y@QQ}}` — and the inner one finishing does not mean the
// outer one has.
// The outermost word of the nesting is recorded alongside, and only the first
// call fills it in: a dialect that names "the word" means the one the command
// line holds, not the operand a failure happened to be reached through.
func (r *Runner) inWord(w *syntax.Word) func() {
	prevWord, prevSpan := r.expandingWord, r.expandingSpan
	prevOuter, prevArith := r.expandingOuterWord, r.expandingArith
	prevDeferred, prevLive := r.deferredInThisWord, r.liveMarkedInThisWord
	r.expandingWord, r.expandingSpan = w, 0
	r.expandingArith = ""
	r.deferredInThisWord, r.liveMarkedInThisWord = false, false
	if r.expandingOuterWord == nil {
		r.expandingOuterWord = w
	}
	return func() {
		r.expandingWord, r.expandingSpan = prevWord, prevSpan
		r.expandingOuterWord, r.expandingArith = prevOuter, prevArith
		r.deferredInThisWord = prevDeferred
		r.carryLiveMarksOut(prevLive)
	}
}

// carryLiveMarksOut puts back the live-mark state inWord saved, once the word
// around it has been put back. Live marks an operand wrote are carried out
// into that word — `${${s:s/Q/?/}}` and `${x:-${s:s/Q/?/}}` glob — so it
// reads them too, in the span that holds the operand and no other. A word of
// its own reads none.
//
// liveMarkedAt needs no saving: only writing marks moves it, so an operand
// that wrote none left the enclosing word's where it was.
//
// It is a method of its own, and inWord saves no more than it does, so that
// inWord stays cheap enough to inline and the closure it returns stays on the
// stack at every call site.
func (r *Runner) carryLiveMarksOut(prevLive bool) {
	if r.expandingWord != nil && r.liveMarkedInThisWord {
		r.liveMarkedAt = wordSpan{r.expandingWord, r.expandingSpan}
		return
	}
	r.liveMarkedInThisWord = prevLive
}

// expandOneWordFields is that pipeline stopped before the match, giving the
// fields in their marked form. See expandWordEscaped for why the two stages
// are separable.
func (r *Runner) expandOneWordFields(w *syntax.Word) []string {
	fields, _ := r.expandWordFieldsTracked(w, false)
	return fields
}

// expandWordFieldsTracked is expandOneWordFields with the provenance of each
// field's bytes kept beside it, for the one caller that asks: brace expansion
// run after the word rather than before it. See interp/bracefields.go.
//
// A parameter and a second result rather than a pair of fields on the runner,
// because it is neither state nor a stack — it belongs to this one call, and
// a clone has nothing to own. See TestACloneOwnsEveryStack.
func (r *Runner) expandWordFieldsTracked(w *syntax.Word, track bool) ([]string, [][]fieldSeg) {
	if w == nil {
		return nil, nil
	}
	// Spent at once, so that nothing expanded *inside* this word inherits
	// it: an operand word is a word of its own and is not a name the braces
	// made. See interp/braceemptyalt.go.
	braceName := r.braceName
	r.braceName = false
	// Before anything reads the spans, because the run may divide them
	// differently from the parse. See wordForRun.
	w = r.wordForRun(w)
	// The position the caller armed, spent here so that nothing expanded
	// inside this word inherits it. See interp/equalscontextposition.go.
	outside, restorePosition := r.spendTheEqualsContextPosition()
	defer restorePosition()
	equalsTilde, restoreEqualsTilde := r.spendTheEqualsTildeContext()
	defer restoreEqualsTilde()
	// The tilde passes rewrite the spans they expand, so they are given a
	// copy: the word belongs to the parsed program, and a function's body is
	// expanded again on its next call. Writing into the tree kept the first
	// call's home directory — `f(){ print ~ }; f; HOME=/y; f` printed the
	// old one twice — and kept a magicequalsubst reading after the option
	// went off (#5155).
	w = spansCopiedForTildes(w)
	// How many bytes at the front of the first span the tilde wrote, which
	// a word whose text splits does not split. See the loop below.
	tildeLen := r.expandTildeLenThrough(w, true)
	// And the tildes a word that merely *looks* like an assignment gets in
	// one column. Beside expandTilde because it is the other half of the same
	// question — where in a word a `~` is eligible at all — and after it,
	// since a word the tilde opens has already been answered. See
	// interp/assignmentshapedword.go.
	if !outside {
		r.expandAssignmentShapedWord(w, equalsTilde)
		w = r.wordEquals(w)
	}
	// Under `shfileexpansion` the word's `=` was answered before its braces
	// and its expansions were, so what they produced is not looked at
	// again. See Runner.SetShFileExpansion.
	if !r.shFileExpansion {
		w = r.expandEquals(w)
	}

	// Fields are built up span by span. A span joins onto the field before it
	// unless splitting started a new one, which is what makes x$(f)y attach
	// its literal text to the first and last resulting fields.
	b := newWordFields()
	tildeMarked := wroteTildeMarks(w.Spans)
	if track {
		// The runs of each field, kept for the brace pass that runs after
		// the word rather than before it. See interp/bracefields.go.
		b = newTrackedWordFields()
	}
	// And, in the one column where a written brace ends field splitting, the
	// spans that stand behind one: `IFS=:; v=a:b; echo x{p,q}$v` is
	// `xpa:b xqa:b` there and `xpa xqa b` in the other column that takes
	// this road. A *list* behind the brace still makes fields of its own —
	// `set -- 1 2; echo x{p,q}$@y` is three words in both — which is what
	// splitNever leaves alone. See Semantics.BraceStopsFieldSplitting.
	unsplit := r.braceSplitStopSpans(w.Spans)
	// And, in the one column where the same written brace takes the match
	// away from a `*` or a `[` an expansion produces behind it: `g='*'; echo
	// {z,y}$g` is `z* y*` there and `za zb zq y*` in bash 5.3.20. A produced
	// `?` still matches, which is what says this is a character set and not
	// "the rest of the word is text". See interp/braceglobstop.go.
	stopsGlob := r.braceGlobStopSpans(w.Spans)
	// Restored rather than cleared: a substitution in this word runs a
	// program whose own words are read on their own terms, and the span this
	// word is in is what they come back to.
	defer func(prev bool) { r.braceStopsGlob = prev }(r.braceStopsGlob)
	// And whether a written class escape in this word survives quote removal
	// as one. Asked of the whole word here, exactly as Runner.patternOf asks
	// it of a pattern operand: the two are the same question about the same
	// spans, and the field path had no answer for it at all — so
	// `echo ~(K)a\db` globbed for `adb` where that shell globs for `a1b`.
	// See interp/kshclassescape.go.
	defer func(prev bool) { r.tildeGlobClassWord = prev }(r.tildeGlobClassWord)
	r.tildeGlobClassWord = tildeGlobClasses(w.Spans, r.lang().TildeGroup)

	// Whether an expansion has already failed on this word. Every shell in
	// the panel abandons the word at the first failure rather than going on
	// to diagnose the rest of it, measured — `printf "[%s]" "${(q)x}"
	// "${(qq)x}"` is one line of diagnosis in all six columns and was four
	// here. The state before the loop is what is compared against, because a
	// caller may have failed already and this word is not responsible for
	// that.
	failed := r.expandErr
	defer r.inWord(w)()

	// The arming is for *this* word's own literal text and nothing inside
	// it: a command substitution in the word runs a program whose words are
	// expanded the ordinary way. See splittingTheSubstitutedWord.
	splitting := r.splitWordLiterals
	if splitting.on {
		r.splitWordLiterals = splitLiterals{}
		defer func() { r.splitWordLiterals = splitting }()
	}

	for i, s := range w.Spans {
		if (r.expandErr && !failed) || r.ctl == controlExit {
			break
		}
		r.expandingSpan = i
		r.braceStopsGlob = i < len(stopsGlob) && stopsGlob[i]
		if r.quotedSubscriptKeepsTheField(s) {
			// The subscript's quoting counts for the word, as a quoted null
			// written in front of the expansion would. See
			// Runner.quotedSubscriptKeepsTheField.
			b.reached(true)
			b.keepOpen()
		}
		// The head of the word, for the `${~spec}` flag: nothing has been
		// accumulated in front of this span. An empty span in front of it
		// leaves the head where it was, which is measured — `${empty}${~t}`
		// expands and `x${~t}` does not.
		head := b.head()
		// `$@` is the one expansion that yields more than one field on its
		// own, so it cannot go through expandSpan, which returns a string.
		// The first parameter joins onto whatever precedes it and the last
		// stays open for whatever follows — which is why `x$@y` attaches its
		// literal text to the first and last fields rather than becoming
		// words of its own.
		// The list half and the scalar half are two readers of one
		// expansion, and they are siblings rather than one inside the other
		// — so a subscript's substitutions are held around the pair, here,
		// and not inside either. See subscriptSubstHold (#3240).
		release := r.armSubscriptSubsts(s)
		policy := splitByDialect
		if i < len(unsplit) && unsplit[i] {
			policy = splitNever
		}
		parts, marks, atList := r.expandAt(s, policy, head)
		var text string
		var split bool
		if !atList {
			text, split = r.expandSpan(s, policy, head)
		}
		release.undo()
		// A value's own tilde-mark code points, told from the marks. See
		// tildeMarkEscape.
		parts, text = escapeValueParts(tildeMarked, s, parts), escapeValueText(tildeMarked, s, text)
		if atList {
			if len(parts) == 0 && s.Quoting != syntax.Unquoted {
				// A quoted `$@` — or a quoted `${a[@]}` — that produced no
				// field at all. What that takes with it is an axis, resolved
				// by wordResult once the whole word has been read, because two
				// of the three readings depend on what comes *after* this
				// span. See Semantics.EmptyListTakesTheWord.
				b.listProducedNothing(inAQuotedRunOfItsOwn(w.Spans, i))
			}
			// The edges of what the list split into, which is the scalar
			// path's pair of records taken over the list: a boundary at
			// either end with nothing to show for itself, so an element
			// that split away to nothing still closes the field in front
			// of the expansion and opens the one behind it. See
			// interp/splitawayedge.go.
			r.addSpan(&b, s, parts, marks, false)
			continue
		}
		substituted := false
		if !split && splitting.splits(r, s, text) {
			// Text of the word a `-` or `+` substituted is part of an
			// unquoted expansion's result and splits with it. See
			// splittingTheSubstitutedWord.
			split = true
			substituted = true
		}
		if !split {
			if text == "" && s.Quoting != syntax.Unquoted && b.separated() &&
				(!b.sepWritten || r.ask(r.sem().EmptyQuotesAfterASeparatorAreAField,
					"an empty quoted word behind a separator being a field of its own")) {
				// `${v:+p ""}` — the quoted nothing behind the blank is a
				// field in bash, dash and BusyBox ash and is not one in
				// ksh93. It is the one span that carries no text and still
				// has to open the field the separator asked for.
				//
				// Only a separator *written* in the substituted word asks.
				// One that arrived in an expansion's result opens the field
				// in every column, ksh93 included: `v=" "; … a${v}""` is
				// `[a][]` in bash 5.3.20, ksh93u+, dash and BusyBox ash
				// alike (#3395).
				b.flush()
			}
			b.text(text, spanSegKind(s))
			if text != "" || s.Quoting != syntax.Unquoted {
				// A quoted *literal* is a quoted null the word keeps whatever
				// else is in it — `printf '[%s]' "$@"''` is one field in every
				// column — and so is a command substitution that came out
				// empty, in the one column that reads the two apart. What the
				// axis is about is an empty **parameter** expansion, which is
				// the only span here that does not bring the word back. See
				// Semantics.EmptyListTakesTheWord.
				b.reached(text != "" || s.Kind != syntax.ParamExp ||
					inAQuotedRunOfItsOwn(w.Spans, i))
				// And it is a field whatever it came to, which is the other
				// half: a quoted null carries no text and still leaves a
				// word behind, so nothing an empty element does afterwards
				// can remove it. `""${a[@]}` on `('' 2)` is `[][2]` in
				// every column.
				b.keepOpen()
			}
			continue
		}
		ifs, set := r.ifs()
		// The `${~spec}` flag's tilde half reaches each field the value
		// split into, not only the head of the value: measured under
		// `SH_WORD_SPLIT`, `v='~/zz ~/qq'; ${~v}` is *both* directories in
		// the shell that has the construct. Splitting runs first and every
		// field it produced is at the head of a word of its own, exactly as
		// the elements of a list are.
		//
		// An unquoted expansion of an empty value produces no field at all,
		// so ordinarily nothing is appended and nothing is started — which
		// add answers, along with the one reading that is not "nothing":
		// a distributive span with no elements takes the word with it.
		// A separator at either end of what was split is a boundary in its
		// own right, and the field it closes is closed even where nothing
		// stands on the other side of it. `v=" "; printf "[%s]" a${v}b` is
		// two fields in bash 5.3.20, ksh93u+, dash and BusyBox ash and was
		// one here, because splitting a value that is nothing but separators
		// produces no field and the text on either side went on sharing one.
		// The same shape reaches an ordinary value with a separator at one
		// end — `v=" b"; … a$v` and `v="b "; … ${v}c` — and, in every column
		// including zsh, a command substitution whose output is blanks.
		//
		// A value that is *empty* is not this: `v=""; … a${v}b` is `ab` in
		// all five, so it is the separator that closes the field rather than
		// the expansion having produced no field.
		//
		// The two edges are not the same question, which is why one is read
		// off the text and the other off the split. A *leading* delimiter
		// holding a non-whitespace separator already has the splitter's own
		// empty field standing for it, so recording a boundary as well would
		// be the field twice. A *closing* delimiter has nothing standing for
		// it whether it is whitespace or not — the splitter absorbs it — so
		// the boundary is the split's own answer, and `IFS=:` over
		// `a${v}b` with `v=":"` is `[a][b]` in bash 5.3.20, ksh93u+ and dash
		// where it was the single field `ab` here (#3373). The one reading
		// that does write a closing field is zsh's, and there the split says
		// so rather than this line having to know it: see
		// TrailingSeparatorEndsAField and splitFieldsAskEdge.
		// What a leading `~` became is not the word's own text and does not
		// split with it. Measured 2026-10-02 on zsh 5.9.2 under `emulate -L
		// sh` with `HOME='/a b'`: `${1:-~}` is the one field `/a b`, and
		// `${1:-~/x y}` is `/a b/x` and `y` (#5151).
		produced := ""
		if substituted && i == 0 && tildeLen > 0 && tildeLen <= len(text) {
			produced, text = text[:tildeLen], text[tildeLen:]
		}
		lead := leadingSeparatorEdge(text, nil, ifs, set)
		fields, openEnd := r.splitFieldsAskEdge(text, nil, ifs, set)
		if produced != "" {
			if len(fields) == 0 {
				fields = []string{produced}
			} else {
				fields[0] = produced + fields[0]
			}
		}
		// No marks: what the splitter made of a scalar is an ordinary field,
		// empty ones included — `IFS=:; v=':b'; $v` is `[][b]` in bash,
		// ksh93 and dash. The **edges** travel with them, because the
		// distributive rule makes a field of each one where the lay-in rule
		// makes a boundary. See interp/spreadedges.go.
		r.addSpan(&b, s, r.tildeFlagElements(s, head, fields),
			listMarks{edges: listEdges{lead: lead, openEnd: openEnd}}, substituted)
	}

	fields := r.wordResult(&b)
	// A tilde whose name ran through a quote or an expansion, read now that
	// the word has come to its text. See tildeThroughMark.
	if tildeMarked {
		fields = r.resolveFieldsTildesThrough(fields)
	}
	if fields == nil && r.braceNameCameToNothing(&b, braceName) {
		// The quoted null every column keeps, for an alternative that came
		// to nothing rather than for one somebody wrote.
		return []string{""}, nil
	}
	return fields, b.segs
}

// wordFields is the fields of one word as it is assembled, span by span.
//
// The shape is a run of finished fields followed by a run of *open* ones:
// text from a later span joins every open field, and every open field is
// finished the moment a span starts a new one after it. Ordinarily the open
// run holds exactly one field — the word being built — and it grows only
// where a distributive expansion multiplies it, which is why the state is a
// run and not the single trailing field it used to be.
//
// One copy, because there were two: an ordinary word and a redirection
// target, which reads its own word twice and had the lay-in rule typed out a
// second time. globFields is a function for the same reason, and this is the
// stage in front of it.
type wordFields struct {
	// all is the fields, finished ones first.
	all []string
	// keep is, per field, whether anything reached it that is not an empty
	// element of an unquoted list. A field still empty when the word is
	// finished and never kept is the null field every shell in the panel
	// removes; one that a literal, a quoted null or any other expansion
	// joined is a field whatever it came to. Parallel to all, and see
	// interp/emptynullfield.go for the measurement.
	keep []bool
	// open is where the run of open fields begins. all[:open] is finished.
	open int
	// sep is a separator written in the word a `-` or `+` substituted, with
	// nothing yet behind it: the fields it closed are finished, and the next
	// thing to arrive opens a field of its own. Deferred so that a separator
	// ending the word opens nothing. See wordFields.separate.
	sep bool
	// sepWritten is whether the waiting separator was written in the word a
	// `-` or `+` substituted, rather than arriving in an expansion's result.
	// Only the written kind asks EmptyQuotesAfterASeparatorAreAField (#3395).
	sepWritten bool
	// leadEdge is a separator that arrived before anything else had, and
	// leadEdgeWritten whether one of those was written in the word rather
	// than produced by an expansion in it. See separate.
	leadEdge        bool
	leadEdgeWritten bool
	// any is whether anything at all reached the word — a substitution that
	// produced a field, or literal text, or a quoted empty span. Without it
	// a word that expanded to nothing cannot be told from a word that was
	// never there, and the two are different: one field or none.
	any bool
	// noFields is whether a quoted list expansion in this word produced no
	// field at all, sinceNoFields whether anything has reached the word since
	// the last one that did, and revived whether anything that reached it
	// brings the word back on its own. The three are what
	// Semantics.EmptyListTakesTheWord is read against, and they are separate
	// from `any` because that one cannot tell an empty quoted parameter from a
	// quoted null the word keeps.
	noFields      bool
	sinceNoFields bool
	revived       bool
	// segs is, per field, the runs of text that made it, each saying whether
	// the script *wrote* it — an unquoted literal span of the word — or an
	// expansion produced it. Parallel to all, and built only while tracked
	// is set, which is the one caller that asks: brace expansion run after
	// the fields has to read the braces the script wrote and step over the
	// ones a value happens to hold. See interp/bracefields.go.
	segs    [][]fieldSeg
	tracked bool
}

// fieldSeg is one run of a field's text, and where it came from.
type fieldSeg struct {
	text string
	kind segKind
}

// segKind is where a run of a field's text came from, which is what decides
// whether brace syntax may be read in it. See interp/bracefields.go.
type segKind uint8

const (
	// segProduced is text an *unquoted* expansion produced.
	segProduced segKind = iota
	// segWritten is an unquoted literal span of the word — the text every
	// column reads braces in.
	segWritten
	// segQuoted is a literal span the script wrote inside quotes, which is
	// brace syntax in no column: `echo "{a,b}"` is one word everywhere.
	segQuoted
	// segQuotedProduced is what a *quoted* expansion produced. It is not a
	// brace anywhere — `e='{a,b}'; echo "$e"` is one word in every column,
	// and so is `set -- '{a,b}'; echo "$@"` — and a group the script wrote
	// around it still reads the commas in it where a produced comma is a
	// separator at all: `e=a,b; echo {"$e"}` is `a b` in ksh93u+. The two
	// questions part over quoting and this is the class that says so.
	segQuotedProduced
)

// spanSegKind is where the text a span expanded to came from.
func spanSegKind(s syntax.Span) segKind {
	if s.Kind != syntax.Literal {
		if s.Quoting == syntax.Unquoted {
			return segProduced
		}
		return segQuotedProduced
	}
	if s.Quoting == syntax.Unquoted {
		return segWritten
	}
	return segQuoted
}

// reached records that something arrived in the word, and whether it is
// something that brings the word back on its own.
//
// It is `any` with the two halves the empty-list axis needs beside it: which
// side of the list the arrival is on, and whether it was a quoted null rather
// than an empty parameter. See Semantics.EmptyListTakesTheWord.
func (b *wordFields) reached(revives bool) {
	b.any = true
	b.sinceNoFields = true
	if revives {
		b.revived = true
	}
}

// listProducedNothing records a quoted list expansion that yielded no field.
//
// It clears sinceNoFields rather than only setting the flag, because the
// reading that takes only what stands *before* the list asks about the last one
// in the word: `"${@}${@}"` is no argument in zsh, where the second list is not
// something standing behind the first.
func (b *wordFields) listProducedNothing(ownQuotedRun bool) {
	if ownQuotedRun && b.any {
		// The list stands in a quoted string of its own, so whatever was in
		// the string in front of it is a quoted null the word keeps — see
		// inAQuotedRunOfItsOwn.
		b.revived = true
	}
	b.noFields = true
	b.sinceNoFields = false
}

func newWordFields() wordFields { return wordFields{all: []string{""}, keep: []bool{false}} }

// newTrackedWordFields is newWordFields with the provenance of each field's
// bytes kept beside it. See wordFields.segs.
func newTrackedWordFields() wordFields {
	b := newWordFields()
	b.segs, b.tracked = [][]fieldSeg{nil}, true
	return b
}

// addSeg records a run of text on one field, joining it to the run in front
// of it when both came from the same place — which keeps a word's spans from
// becoming one segment each for no reason.
func (b *wordFields) addSeg(i int, t string, kind segKind) {
	if !b.tracked || t == "" {
		return
	}
	if n := len(b.segs[i]); n > 0 && b.segs[i][n-1].kind == kind {
		b.segs[i][n-1].text += t
		return
	}
	b.segs[i] = append(b.segs[i], fieldSeg{text: t, kind: kind})
}

// openSeg is addSeg over every field still open.
func (b *wordFields) openSeg(t string, kind segKind) {
	if !b.tracked {
		return
	}
	for i := b.open; i < len(b.all); i++ {
		b.addSeg(i, t, kind)
	}
}

// newSeg is the segment list a field that a list or a split produced starts
// with: one run, produced rather than written.
func (b *wordFields) newSeg(t string, kind segKind) []fieldSeg {
	if !b.tracked || t == "" {
		return nil
	}
	return []fieldSeg{{text: t, kind: kind}}
}

// head reports whether nothing has been accumulated in front of the next
// span, which is what the `${~spec}` flag's tilde half asks about.
func (b *wordFields) head() bool { return len(b.all) == 1 && b.all[0] == "" }

// keepOpen records that something reached every field now open that is not an
// empty element of an unquoted list, so none of them can be removed for being
// empty.
//
// Only the empty case needs saying: a field holding text is never removed,
// and a field only ever grows. So this is called where something that carries
// no text still has to leave a field behind — a quoted null, and a field an
// expansion produced that the shells do not treat as a null.
func (b *wordFields) keepOpen() {
	for i := b.open; i < len(b.all); i++ {
		b.keep[i] = true
	}
}

// text joins literal or unsplit text onto every field still open.
//
// kind is where the text came from, which is what the tracked form records
// beside it. See wordFields.segs.
func (b *wordFields) text(t string, kind segKind) {
	if t != "" {
		b.flush()
	}
	b.openSeg(t, kind)
	for i := b.open; i < len(b.all); i++ {
		b.all[i] += t
	}
}

// separate ends the fields now open, so what comes next begins a new one.
//
// For a separator a script wrote inside the word a `-` or `+` substitutes.
// Deferred rather than opened at once, because a separator that ends the word
// opens nothing: `${v:+p }` is one field in bash, ksh93 and dash. And a
// separator with nothing in front of it opens nothing either, which is the
// leading half of the same rule.
func (b *wordFields) separate(written bool) {
	if b.any {
		b.sep = true
		b.sepWritten = written
		return
	}
	// Nothing has reached the word yet, so there is no field for this to
	// close. It is kept all the same, for the one reader that asks whether
	// the word opened on a boundary. See Runner.lastWordEdges.
	b.leadEdge = true
	b.leadEdgeWritten = b.leadEdgeWritten || written
}

// separated reports whether a separator is waiting for something to put in
// the field behind it.
func (b *wordFields) separated() bool { return b.sep }

// flush opens the field a separator asked for, once something arrives to go
// in it.
func (b *wordFields) flush() {
	if !b.sep {
		return
	}
	b.sep = false
	b.all = append(b.all, "")
	b.keep = append(b.keep, false)
	if b.tracked {
		b.segs = append(b.segs, nil)
	}
	b.open = len(b.all) - 1
}

// leadingSeparatorEdge reports whether text begins with IFS *whitespace*,
// which is what says the field in front of it is finished with nothing to
// show for the separator itself.
//
// Whitespace only, because that is the run the splitter discards: a leading
// non-whitespace separator makes the splitter write the empty field itself —
// `IFS=:` over `a${v}` with `v=":b"` is `[a][b]` because that empty joins the
// `a` and the `b` behind it opens a field — and asking for a boundary here as
// well would be the field twice.
//
// The closing edge is not this function's mirror image and used to be: there
// the splitter absorbs the whole delimiter, whitespace or not, so the
// boundary is the split's own answer rather than a reading of the text. See
// splitFieldsOpenEnd.
//
// boundary is the list-boundary mask and is nil everywhere but the one
// dialect reading that has boundaries at all. It is read here rather than
// tested beside the call because the opening *run* is what decides, and a
// caller that only asked "does it start with a boundary" answers
// `IFS=:; set -- "" ':' b; x$@y` three fields where dash and BusyBox ash give
// two: the boundary opens the run, the separator behind it has already
// written the empty field that joins the `x`, and recording a boundary as
// well is the field twice — which is this function's whole subject. See
// interp/listboundary.go.
func leadingSeparatorEdge(text string, boundary []bool, ifs string, ifsSet bool) bool {
	if text == "" || ifsSet && ifs == "" {
		return false
	}
	// The whole opening run, because one delimiter is a run of whitespace, at
	// most one non-whitespace separator, and another run of whitespace — and
	// a run holding the non-whitespace one has already written its own empty
	// field, so it is not a boundary to record here.
	whitespace := false
	for i := 0; i < len(text); i++ {
		if i < len(boundary) && boundary[i] {
			whitespace = true
			continue
		}
		c := text[i]
		if strings.IndexByte(ifs, c) < 0 {
			break
		}
		if c != ' ' && c != '\t' && c != '\n' {
			return false
		}
		whitespace = true
	}
	return whitespace
}

// addSpan puts the fields one span produced into the word, by whichever of
// the two rules the span asks for.
//
// A method on the Runner rather than on the word, because since #4549 the
// choice is not the span's alone: a spec that wrote no `^` takes the answer
// from Semantics.ParamExpansionDistributesOverTheWord, which zsh's
// `RC_EXPAND_PARAM` moves. Keeping the one call to Runner.rcExpandOn here is
// what stops the option reaching some of the five places fields enter a word
// and not the others.
//
// marks.nulls says which of the parts are the empty *elements* an unquoted
// list held, which decides nothing here and everything at the end of the
// word. See interp/emptynullfield.go. The edges beside them are the word
// loop's to apply, because they are boundaries around the span rather than
// anything to lay in — see interp/splitawayedge.go.
func (r *Runner) addSpan(b *wordFields, s syntax.Span, parts []string, marks listMarks, written bool) {
	kind := spanSegKind(s)
	if r.rcExpandOn(s) {
		// The edges are fields of their own under this rule and boundaries
		// under the other — see interp/spreadedges.go.
		sp, spNulls := spreadEdges(parts, marks)
		b.spread(sp, spNulls, kind)
		return
	}
	// The edges of what the split left: a boundary at either end with
	// nothing to show for itself, so a value or an element that split away
	// to nothing still closes the field in front of the expansion and opens
	// the one behind it. See interp/splitawayedge.go.
	if marks.edges.lead {
		b.separate(written)
	}
	b.lay(parts, marks.nulls, kind)
	if marks.edges.openEnd {
		b.separate(written)
	}
}

// lay is the ordinary rule: the first field joins whatever is open, the last
// stays open for whatever follows, and everything between is a word of its
// own. It is what makes `x$@y` attach its literal text to the first and last
// fields rather than becoming words of its own.
func (b *wordFields) lay(parts []string, nulls []bool, kind segKind) {
	if len(parts) == 0 {
		return
	}
	b.flush()
	b.reached(true)
	b.text(parts[0], kind)
	if !nullFieldAt(nulls, 0) {
		// Whatever was open has had something in it that is not an empty
		// element, so it is a field even if that something carried no text.
		// The marked one leaves the fields it joined exactly as it found
		// them — `""${a[@]}` keeps the quoted null's field and `${a[@]}`
		// alone has nothing there to keep.
		b.keepOpen()
	}
	if len(parts) == 1 {
		return
	}
	// The first field closed everything that was open, since a new one
	// started after it. Room for all of them at once: a quoted array of
	// 60,000 elements otherwise regrows both slices a doubling at a time,
	// which was a quarter of what `x=("${(@kv)h}")` allocated (#6362).
	b.all = slices.Grow(b.all, len(parts)-1)
	b.keep = slices.Grow(b.keep, len(parts)-1)
	if b.tracked {
		b.segs = slices.Grow(b.segs, len(parts)-1)
	}
	for i, p := range parts[1:] {
		b.all = append(b.all, p)
		b.keep = append(b.keep, !nullFieldAt(nulls, i+1))
		if b.tracked {
			b.segs = append(b.segs, b.newSeg(p, kind))
		}
	}
	b.open = len(b.all) - 1
}

// spread is the distributive rule the `${^spec}` flag asks for: every open
// field is produced once per part, and all of them stay open, so a second
// distributive span in the same word is a cross product.
//
// Order is measured: `a=(1 2); ${^a}z${^a}` is `1z1 1z2 2z1 2z2`, so the open
// fields are the outer loop and the later span varies fastest.
//
// No parts is not "nothing happens", which is the one place this parts
// company with lay: the word is produced once per element and there are no
// elements, so it is produced no times. Measured, `a=(); x${^a}y` is no word
// at all where `x${a}y` is the single word `xy` — and a field finished before
// it still stands, `a=(1 2); b=(); x${a}z${^b}q` being the single word `x1`.
func (b *wordFields) spread(parts []string, nulls []bool, kind segKind) {
	if len(parts) > 0 {
		b.flush()
	}
	open, openKeep := b.all[b.open:], b.keep[b.open:]
	all := make([]string, 0, b.open+len(open)*len(parts))
	keep := make([]bool, 0, b.open+len(open)*len(parts))
	all = append(all, b.all[:b.open]...)
	keep = append(keep, b.keep[:b.open]...)
	var segs [][]fieldSeg
	var openSegs [][]fieldSeg
	if b.tracked {
		openSegs = b.segs[b.open:]
		segs = append(segs, b.segs[:b.open]...)
	}
	for j, f := range open {
		for i, p := range parts {
			all = append(all, f+p)
			if b.tracked {
				// A copy of the word per element, so the copy carries the
				// runs the word had and the element arrives behind them,
				// produced rather than written.
				copied := append([]fieldSeg(nil), openSegs[j]...)
				if p != "" {
					copied = append(copied, fieldSeg{text: p, kind: kind})
				}
				segs = append(segs, copied)
			}
			// A copy of the word is made per element, so an empty element's
			// copy is the word with nothing added — which is the field the
			// word already was, not a null the list produced.
			keep = append(keep, openKeep[j] || !nullFieldAt(nulls, i))
		}
	}
	b.all, b.keep = all, keep
	if b.tracked {
		b.segs = segs
	}
	// Guarded rather than unconditional, and the guard is equivalent rather
	// than load-bearing: with no parts the open run is now empty, so either
	// there are finished fields — which any cannot change the reading of —
	// or there are none and result answers nil before any is consulted. A
	// mutant setting it unconditionally survives the suite on purpose. It
	// stays because "something was substituted" is false when nothing was,
	// and the field that says so should not be made to lie by a caller that
	// happens not to look.
	if len(parts) > 0 {
		b.reached(true)
	}
}

// result is the fields the word came to, with the two shapes that are no
// field at all reported as nil: a word every span left empty, and a word a
// distributive span with no elements took away.
//
// The second guard is nil against an empty non-nil slice, which every caller
// here reads the same way — the same equivalence globFields writes down, and
// a mutant deleting it survives the suite for the same reason. It stays
// because "no fields at all" has one spelling in this pipeline and both ways
// of arriving there should use it.
func (b *wordFields) result() []string {
	if len(b.all) == 0 {
		return nil
	}
	all := b.withoutNulls()
	if len(all) == 0 {
		return nil
	}
	if len(all) == 1 && all[0] == "" && !b.any {
		return nil
	}
	return all
}

// withoutNulls is the removal every shell in the panel performs last: a field
// an unquoted list's empty element produced, and that nothing in the word
// joined anything to, is not a word.
//
// Read off the fields rather than performed as they arrive, because what
// decides it is what reaches the field *afterwards*: `x${a[@]}y` on a list
// holding one empty element is the one word `xy`, and the same list under
// `${a[@]}` alone is no word at all. Only the last span in the word knows
// which.
func (b *wordFields) withoutNulls() []string {
	null := func(i int) bool { return b.all[i] == "" && !b.keep[i] }
	drop := false
	for i := range b.all {
		if null(i) {
			drop = true
			break
		}
	}
	if !drop {
		return b.all
	}
	out := make([]string, 0, len(b.all))
	var segs [][]fieldSeg
	for i, f := range b.all {
		if null(i) {
			continue
		}
		out = append(out, f)
		if b.tracked {
			segs = append(segs, b.segs[i])
		}
	}
	if b.tracked {
		// In step with what came out, so a caller reading the runs beside
		// the fields is never reading the runs of a field that went.
		b.segs = segs
	}
	return out
}

// inAQuotedRunOfItsOwn reports whether the span at i is in a pair of quotes
// the span in front of it was not in.
//
// It is [syntax.QuotedRunBoundary] with the default a *run* wants taken: where
// the boundary cannot be worked out this answers yes, because that is the
// answer every column in the panel gives — the word is kept — so the worst a
// span nothing can measure costs is a divergence left where it already was.
// See Semantics.EmptyListTakesTheWord.
func inAQuotedRunOfItsOwn(spans []syntax.Span, i int) bool {
	opens, known := syntax.QuotedRunBoundary(spans, i)
	return !known || opens
}

// wordResult is result with the empty-list axis applied, which is the one
// question about a word's fields that cannot be answered span by span: two of
// the three readings depend on what came *after* the list that produced nothing.
//
// Asked only where the three readings part. A word with text in it is a field
// in every column, a word nothing reached at all is no field in every column,
// and a word with no list that came up empty is not this question — so the
// gate is a list that produced nothing, something else that reached the word,
// and no text. See Semantics.EmptyListTakesTheWord.
//
// The redirection-target views deliberately do not go through this: a target is
// one name rather than a list of fields, and nothing measured says the three
// readings part there. See expandRedirectTargetViews.
func (r *Runner) wordResult(b *wordFields) []string {
	if b.noFields && b.any && !b.revived {
		switch r.emptyListReach() {
		case EmptyListReachTheWord:
			return nil
		case EmptyListReachWhatStandsBeforeIt:
			if !b.sinceNoFields {
				return nil
			}
		}
	}
	// The boundaries at the word's two ends, which its fields cannot carry.
	// See Runner.lastWordEdges.
	r.lastWordEdges = wordEdges{
		lead: b.leadEdge, leadWritten: b.leadEdgeWritten,
		trail: b.sep, trailWritten: b.sepWritten,
	}
	// A substituted NUL ends its field here, once the field is whole, in
	// the dialect that reads it that way. See Runner.cutAtNul.
	return r.cutFieldsAtNul(b.result())
}

// wordEdges is the boundary a word's split left at either end: lead before
// anything reached it, trail after the last thing did. Each says whether it
// was written in the word or produced by an expansion in it.
type wordEdges struct {
	lead, leadWritten, trail, trailWritten bool
}

// globFields is pathname expansion, the last stage of a word: it acts on
// whole fields, and a pattern that matches nothing is passed through
// unchanged — unless the run-time option deletes it, which is what glob's
// second result reports. The marks come off here, once the match has had its
// look at them.
//
// One copy, because there are two callers and they were separate loops: an
// ordinary word and a redirection target, which reads its own word twice. A
// change made to one of them and not the other is the shape this repository
// keeps finding, so the stage is a function rather than a paragraph typed
// twice.
//
// The nil guard is equivalent rather than load-bearing, and is written down
// as such: without it a nil argument comes back as an empty non-nil slice,
// which every caller here reads the same way — `len(…) == 0`, or a join that
// is the empty string either way. A mutant deleting it survives the suite on
// purpose. It stays because the nil is the "no fields at all" answer the word
// pipeline returns, and round-tripping it through a stage should not quietly
// change which of the two a caller gets back.
func (r *Runner) globFields(fields []string) []string {
	if fields == nil {
		return nil
	}
	// out stays nil while every field so far has come back as itself, which
	// is what happens to a command line with no pattern in it — and that is
	// most command lines. The slice is built from the first field that
	// actually changes, carrying the untouched ones over, so the ordinary
	// case returns the slice it was given and allocates nothing. It was a
	// fifth of the allocations in the gate's workload (#1403), which has no
	// pattern in it at all.
	var out []string
	begin := func(upTo, extra int) {
		out = make([]string, 0, len(fields)+extra)
		out = append(out, fields[:upTo]...)
	}
	for i, f := range fields {
		if strings.HasPrefix(f, equalsMark) {
			// A field that opens on an operand's own `=`. See equalsMark.
			if out == nil {
				begin(i, 0)
			}
			out = append(out, r.equalsHeadField(f[len(equalsMark):])...)
			continue
		}
		if plainField(f) {
			// Nothing in it a pattern is made of, so it is its own match.
			// See interp/plainword.go.
			if out != nil {
				out = append(out, f)
			}
			continue
		}
		if quotedPlainField(f) {
			// Text with quoted bytes in it and nothing a pattern is made
			// of, so it is its own match once the escapes are off. See
			// quotedPlainField.
			unescaped := globUnescape(f)
			if out == nil {
				if unescaped == f {
					continue
				}
				begin(i, 0)
			}
			out = append(out, unescaped)
			continue
		}
		matches, dropped := r.glob(f)
		switch {
		case len(matches) > 0:
			if out == nil {
				begin(i, len(matches))
			}
			out = append(out, matches...)
		case dropped:
			if out == nil {
				begin(i, 0)
			}
		default:
			unescaped := globUnescape(f)
			if out == nil {
				if unescaped == f {
					continue
				}
				begin(i, 0)
			}
			out = append(out, unescaped)
		}
	}
	if out == nil {
		return fields
	}
	return out
}

// expandWordNoSplit expands a word without field splitting or globbing, for
// the contexts that have neither: inside `[[ ]]`, and a redirection target. It
// is a separate entry point rather than a flag on the runner because the
// caller knows which context it is in and the expander should not have to
// guess.
//
// A tilde still expands. Not splitting is not the same as not expanding, and
// leaving it out made `[[ -f ~/x ]]` false in a home directory that has the
// file — which every shell with `[[ ]]` answers true.
//
// splitNever, because not splitting here is unanimous: asking the axis anyway
// made the bare core refuse `x=$two` and `[[ $two = "a b" ]]` over a question
// every shell in the panel answers the same way in these positions.
func (r *Runner) expandWordNoSplit(w *syntax.Word) []string {
	if w == nil {
		return nil
	}
	return []string{r.wordTextNoSplit(w, nil)}
}

// wordTextNoSplit is expandWordNoSplit's one loop, with a seam for the caller
// that needs to know which part of the finished text was quoted.
//
// mark, where it is not nil, is handed each span's text together with the
// span it came out of, and what it answers is what goes into the word. That
// is the only channel quoting has left by this point: a word is a sequence of
// spans precisely so the expander can tell the quoted parts from the live
// ones, and joining them into a string is where that is spent.
//
// The whole span rather than its quoting alone, because the two callers ask
// different questions of it. A replacement's `&` is live when the span was
// written unquoted, whatever kind of span it was; a condition operand's
// bracket is content unless the span is an unquoted *literal*, since a
// bracket a value carries is no more syntax there than one behind a quote.
//
// The glob marks are removed a span at a time rather than once at the end,
// which is the same string: a mark is always written immediately in front of
// the byte it marks and both come out of one span, so no mark straddles a
// boundary. Doing it here is what lets mark see the text a script would, and
// lets the marks it adds of its own survive to the caller.
func (r *Runner) wordTextNoSplit(w *syntax.Word, mark func(syntax.Span, string) string) string {
	return r.wordTextUnsplit(w, mark, false, false)
}

// wordTextGlobMarked is the same one word, the same one pass, with the glob
// marks left **in**: the finished text still says which of its
// metacharacters were written live and which came out of quotes.
//
// The one caller is a `[[ … ]]` operand that ends in a glob qualifier group,
// which is the one word in a condition that goes on to match against the
// filesystem — see interp/condqualifier.go. It needs the marked form for the
// reason expandWordEscaped gives: an unmarked field has lost the difference
// between an asterisk a script wrote and one a parameter held, and no amount
// of escaping afterwards can put it back.
//
// Nested globbing stays suspended exactly as it is for every other unsplit
// word. What is different here is only where the marks come off — at the
// match, by the caller, rather than a span at a time on the way past.
func (r *Runner) wordTextGlobMarked(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	return r.wordTextUnsplit(w, nil, true, false)
}

// wordTextUnsplit is the loop all three share. keepMarks says the glob
// marks survive it; colonTildes says the word is an assignment's value, where
// a colon begins a tilde segment of its own.
func (r *Runner) wordTextUnsplit(
	w *syntax.Word,
	mark func(syntax.Span, string) string,
	keepMarks, colonTildes bool,
) string {
	if mark == nil {
		// A plain scalar's value is its own text here, escaped or not: it
		// holds nothing to escape, no tilde and no NUL. See plainParamWord.
		if v, ok := r.plainParamValue(w); ok {
			return v
		}
		if v, ok := r.plainArithValue(w); ok {
			return v
		}
	}
	w = spansCopiedForTildes(r.wordForRun(w))
	// A prefix running through a quote or an expansion is marked and read at
	// the end. See tildeThroughMark.
	if colonTildes {
		r.expandTildeInThrough(w, tildeEndsAtASlashOrColon)
	} else {
		r.expandTildeLenThrough(w, true)
	}
	failed := r.expandErr
	// "Without globbing" has to reach the *nested* expansions too, and it did
	// not: a `:-` word builds its fields through expandWord, which matches,
	// so `p=${u:-*}` assigned the directory listing where every shell in the
	// panel assigns one asterisk. The promise this entry point makes is kept
	// here rather than at each of the places that could break it.
	defer r.withoutGlobbing()()
	defer r.inWord(w)()
	var b spanText
	tildeMarked := wroteTildeMarks(w.Spans)
	for i, s := range w.Spans {
		if (r.expandErr && !failed) || r.ctl == controlExit {
			// The word is abandoned at its first failed expansion, here as
			// in the splitting path.
			break
		}
		r.expandingSpan = i
		head := b.Len() == 0
		// An assignment's colon begins a tilde segment, so a substituted
		// tilde is at a head after one as surely as at the front of the
		// value: `q=a:${~t}` with `t='~/zz'` is the home directory, and
		// `q=a:${t}` — the same value without the flag — is not. Measured on
		// zsh 5.9.2, the one grammar in the panel with the flag. The colon
		// counts whatever it came from, a literal or another expansion, and
		// counts through quotes: `q="a:"${~t}` expands too.
		if colonTildes && !head && strings.HasSuffix(b.String(), ":") {
			head = true
		}
		var text string
		// Held around the pair rather than inside either half, for the
		// reason expandOneWordFields gives. See subscriptSubstHold (#3240).
		release := r.armSubscriptSubsts(s)
		if parts, _, ok := r.expandAt(s, splitNever, head); ok {
			text = r.joinUnsplitEscaped(s.Param, parts)
		} else {
			text, _ = r.expandSpan(s, splitNever, head)
		}
		release.undo()
		text = escapeValueText(tildeMarked, s, text) // see tildeMarkEscape
		if !keepMarks {
			text = globUnescape(text)
		}
		// The colons *inside* the substituted text begin segments of their
		// own, and those do not depend on the head: `q=a${~p}` with
		// `p='~/x:~/y'` keeps the first tilde, which is not at a head, and
		// expands the second, which follows a colon.
		if colonTildes && r.tildeHalfOn(s) {
			text = r.substitutedColonTildes(text)
		}
		if mark != nil {
			text = mark(s, text)
		}
		b.WriteString(text)
	}
	// The same cut an ordinary word's fields get, on the one text this
	// reading makes. See Runner.cutAtNul.
	if !tildeMarked {
		return r.cutAtNul(b.String(), keepMarks)
	}
	return r.resolveTildesThrough(r.cutAtNul(b.String(), keepMarks), keepMarks)
}

// spanText joins the texts of a word's spans, and hands back the first one
// itself while it is the only one. A strings.Builder copies even a single
// piece, which was an allocation on every `x=${s#*/}` for a value that was
// already a string (#6353).
type spanText struct {
	only string
	b    strings.Builder
	n    int
}

func (t *spanText) WriteString(s string) {
	switch t.n {
	case 0:
		t.only = s
	case 1:
		t.b.Grow(len(t.only) + len(s))
		t.b.WriteString(t.only)
		t.b.WriteString(s)
	default:
		t.b.WriteString(s)
	}
	t.n++
}

// addByte adds one byte, which is never the only text a caller keeps
// as-is, so it is joined the ordinary way. Not named WriteByte, because that
// name promises io.ByteWriter's error, and this cannot fail.
func (t *spanText) addByte(c byte) {
	if t.n == 1 {
		t.b.WriteString(t.only)
	}
	t.n = max(t.n, 1) + 1
	_ = t.b.WriteByte(c)
}

func (t *spanText) String() string {
	if t.n <= 1 {
		return t.only
	}
	return t.b.String()
}

func (t *spanText) Len() int { return len(t.String()) }

// expandRedirectTargetViews expands a redirection's target once and returns
// the three readings of it: the fields an ordinary word would have become,
// the words it comes to when nothing is *split* but everything else happens,
// and the text it comes to when nothing is split or matched at all.
//
// One pass, because the readings must not each run the command substitutions
// in `> $(f)`. And a pass of its own rather than three calls, because
// splitting is quoting-aware — `"$e"` with a space in it is one field and
// `$e` is two — so the unsplit text cannot be recovered by joining the
// fields, and the fields cannot be recovered by splitting the text.
//
// The fields view splits without consulting the splitting axis: it exists to
// show what the ordinary-word reading *would* be, and whether that reading
// applies is the redirection's own axis, asked by the caller exactly where
// the views differ. Asking here as well made the bare core refuse
// `> $two` for splitting — the wrong axis, and asked even when the target
// was one word under both readings.
//
// The **words** view is the middle one, and it is the reading of the dialect
// that does not split a target: an array is still several words there, a
// pattern is still matched, and a scalar holding a space is still one name.
// `v=(f g); cat <$v` is two words and `e="f g"; cat <$e` is one, which is
// exactly the difference the text view cannot express — it joins both to
// `f g`. See redirectTarget, which is the only caller and which decides what
// several words mean (#1792).
func (r *Runner) expandRedirectTargetViews(w *syntax.Word) (fields, words []string, plain string) {
	if w == nil {
		return nil, nil, ""
	}
	w = r.wordForRun(w)
	w = spansCopiedForTildes(w)
	r.expandTildeLenThrough(w, true) // marks resolved below; see tildeThroughMark
	// The word is recorded here for the same reason expandOneWordFields
	// records its own: a diagnostic raised inside the expansion names the
	// text it sits in, and a target reached through this second walk was
	// reaching it with nothing recorded at all. One dialect's second line
	// after a refused `$( … )` body quotes the script from the start of the
	// word holding it — see Runner.substWordEcho — and a target got no
	// second line rather than a quote from the wrong place (#3355).
	defer r.inWord(w)()

	f := newWordFields()
	u := newWordFields()
	var b strings.Builder
	tildeMarked := wroteTildeMarks(w.Spans)

	for _, s := range w.Spans {
		head := b.Len() == 0
		// Held around the pair, for the reason expandOneWordFields gives:
		// the two halves are siblings and a subscript's substitutions belong
		// to the span rather than to either of them. A redirection target is
		// a word like any other — `: > "f${a[$(g)]-D}"` ran `g` twice where
		// the panel runs it once. See subscriptSubstHold (#3240).
		release := r.armSubscriptSubsts(s)
		parts, marks, atList := r.expandAt(s, splitAlways, head)
		parts = escapeValueParts(tildeMarked, s, parts) // see tildeMarkEscape
		if atList {
			// The plain view is the one that keeps no fields, so it is the
			// one the separator rule applies to. The fields view below is
			// untouched: whether the target is read as fields at all is the
			// redirection's own axis, and it is asked by the caller.
			b.WriteString(r.joinUnsplitEscaped(s.Param, parts))
			// addSpan and not lay, though nothing can tell them apart here
			// today: a target holding a distributive expansion is not one
			// field under either rule, so redirectTarget's two readings
			// already differ and the axis sends the one dialect that has
			// the flag to the plain view. A mutant writing lay here
			// survives. It stays add because the lay-in rule has one home,
			// and the shape this repository keeps finding is the second
			// copy that did not get the change.
			// And the edges of the list's own split, to both views for the
			// reason the marks go to both: `a=(' ' 2); >x${a[@]}y` names
			// two files in zsh 5.9.2 and is an ambiguous redirect in bash
			// 5.3.20, which is one boundary read two ways. See
			// interp/splitawayedge.go.
			r.addSpan(&f, s, parts, marks, false)
			// The words view takes the same parts: an array is several words
			// however the splitting axis is answered, which is the half of
			// this reading that is not the text view.
			r.addSpan(&u, s, parts, marks, false)
			release.undo()
			continue
		}
		text, split := r.expandSpan(s, splitAlways, head)
		release.undo()
		text = escapeValueText(tildeMarked, s, text)
		b.WriteString(text)
		// And never splits, whatever the span asked for — except a command
		// substitution, which is split in the shell that reads the words
		// view: measured 2026-10-02 on zsh 5.9.2, `cat <$(echo f1 f2)` reads
		// both files and `echo hi >$(echo o1 o2)` fills both, where `x="f1
		// f2"; cat <$x` is one name (#5155). The fields view below is the
		// other reading's and is untouched.
		if split && s.Kind == syntax.CommandSubst && s.Quoting == syntax.Unquoted {
			ifs, set := r.ifs()
			r.addSpan(&u, s, r.splitFieldsAsk(text, ifs, set), listMarks{}, false)
		} else {
			u.text(text, segProduced)
			if text != "" || s.Quoting != syntax.Unquoted {
				u.any = true
				u.keepOpen()
			}
		}
		if !split {
			f.text(text, segProduced)
			if text != "" || s.Quoting != syntax.Unquoted {
				f.any = true
				f.keepOpen()
			}
			continue
		}
		ifs, set := r.ifs()
		r.addSpan(&f, s, r.splitFieldsAsk(text, ifs, set), listMarks{}, false)
	}
	// A substituted NUL ends a target's name where it ends any other word's,
	// in every one of the three views. See Runner.cutAtNul.
	plain = r.cutAtNul(globUnescape(b.String()), false)
	words = r.cutFieldsAtNul(u.result())
	fields = r.cutFieldsAtNul(f.result())
	if tildeMarked {
		plain = r.resolveTildesThrough(plain, false)
		words = r.resolveFieldsTildesThrough(words)
		fields = r.resolveFieldsTildesThrough(fields)
	}
	if words != nil {
		words = r.globFields(words)
	}
	if fields == nil {
		return nil, words, plain
	}
	return r.globFields(fields), words, plain
}

// redirectTargetViewsOf is expandRedirectTargetViews over the several words a
// target's braces made, for the reading that expands them there: `: >
// d/{a,b,c}` names three files rather than one whose name holds the braces.
// See Runner.redirectTarget, which is the only caller and which decides
// whether the braces are this shell's to read at all.
//
// Each word is expanded on its own, which is the arithmetic the argument path
// already has: they share every span but the group, so `> $(f){a,b}` runs `f`
// once per name exactly as `echo $(f){a,b}` does here. Expanding the target as
// written first and then expanding each of these would run it once more again,
// which is why the caller does not.
//
// The three views are those words' views laid end to end. The plain view is
// the one that keeps no names apart, so it is them joined by a space —
// reached only where a reading wants a single filename out of several, which
// is not a reading that expands a target's braces in the first place.
func (r *Runner) redirectTargetViewsOf(made []*syntax.Word) (fields, words []string, plain string) {
	plains := make([]string, 0, len(made))
	r.eachBraceName(made, func(bw *syntax.Word) {
		f, u, p := r.expandRedirectTargetViews(bw)
		fields = append(fields, f...)
		words = append(words, u...)
		plains = append(plains, p)
	})
	return fields, words, strings.Join(plains, " ")
}

// substitutedWordFields expands the word a `-` or `+` substituted, keeping the
// fields it produces rather than joining them.
//
// It answers false when this expansion is not one of those, or when the word
// is not what it came to — both of which leave the caller to carry on as
// before. The test for which it came to is testFires, the same one
// expandParam applies, so the two cannot drift apart.
func (r *Runner) substitutedWordFields(s syntax.Span, sp splitPolicy, head bool) ([]string, bool) {
	e := s.Param
	if e.Arg == nil || e.Length || e.Indirect {
		return nil, false
	}
	if e.Op != syntax.ParamDefault && e.Op != syntax.ParamAlternate {
		return nil, false
	}
	// Whatever the parameter is — a plain name, one element, or the whole
	// array. The fields come from the *word*, so `${x+${b[@]}}` and
	// `${a[0]+${b[@]}}` are two fields exactly as `${a[@]+${b[@]}}` is.
	// Measured in bash and ksh93; restricting this to `[@]` made the first
	// two come back joined.
	fires := r.testFires(e)
	if (e.Op == syntax.ParamDefault && !fires) ||
		(e.Op == syntax.ParamAlternate && fires) {
		// The parameter is what it came to, not the word.
		return nil, false
	}
	// expandWord either way: it builds fields span by span, so a literal
	// stays one field and a nested `${b[@]}` contributes its own — which is
	// the difference between `"${a[@]+p q}"` being one field and
	// `"${a[@]+${a[@]}}"` being two. Each span carries the quoting it was
	// written with, so the outer quotes need no separate handling.
	//
	// The `${` is open around whatever this word holds, though, and one
	// dialect says so at end of input: a substitution refused in here is
	// inside a brace that never closed, and inside this expansion's quoting
	// if it had any. See Runner.inBraceOperand and substLevel (#3355).
	defer r.inBraceOperand(s.Quoting)()
	if a, written := splitFlagParity(s); written && sp != splitNever {
		// A `${=spec}` whose word is what substituted splits the word as it
		// expands rather than the text it came to, so the word's own quoting
		// still protects: measured 2026-10-02 on zsh 5.9.2 with `set A 'b c'`
		// and `v='x y'`,
		//
		//	${=1+"$@"}        A, b c          a quoted list keeps its fields
		//	${=1+"$v"$v}      x yx, y         the quoted half is one field
		//	${=nosuch-"p q" r s}  p q, r, s
		//	"${=1+a b}"       a, b            the word's text splits in quotes
		//	"${=1+$v}"        x y             an expansion the quotes reach
		//	                                  does not
		//
		// which is the reading an `(A)` assignment's operand already has —
		// see splittingTheAssignedWord — and the text is then not split a
		// second time: see Runner.substitutedWordSplit (#5151).
		//
		// A doubled `==` is the same question answered no, and it reaches
		// the word the same way: under `emulate sh`, `p='1 2' q='3 4';
		// ${==1:-$p $q}` is the one word `1 2 3 4` — neither the
		// expansions nor the blank between them split.
		defer r.splittingTheOperatorWord(a, s.Quoting != syntax.Unquoted)()
		r.substitutedWordSplit = e
		if s.Quoting != syntax.Unquoted {
			defer r.withoutGlobbing()()
			return r.escapeAll(r.expandWord(e.Arg)), true
		}
		return r.tildeFlagFields(s, head, r.expandWordEscaped(e.Arg)), true
	}
	if s.Quoting != syntax.Unquoted {
		// Quoted, so the word substitutes as *text* and nothing in it is a
		// pattern. Measured on zsh 5.9.2: `"${nosuch:-*}"` is one asterisk
		// and `"${nosuch:-*(.)}"` is four characters, where this listed the
		// directory — the escaping ran after the matching rather than
		// instead of it, which no amount of escaping afterwards can undo.
		//
		// Switched off through the same field `set -f` uses, because it is
		// the same question asked from a different place.
		defer r.withoutGlobbing()()
		return r.escapeAll(r.expandWord(e.Arg)), true
	}
	if sp == splitNever {
		// Nothing here is going to be split, so the word is a *value* and
		// its own joins are the ones that decide it. That is not the same as
		// the fields below joined with a space afterwards, and the two part
		// company on `$*`: measured 2026-09-20 with `set -- 'a:b' c` under
		// `IFS=:`, `w=${nope-$*}` is `a:b:c` in bash 5.3.20, bash 3.2.57,
		// ksh93u+, zsh 5.9.2 and dash 0.5.12 alike, and was `a b c` here.
		// The list joined on the first character of IFS in the shell that
		// produced it, and this path threw that away by handing back the
		// elements and letting joinUnsplit rejoin them under the *outer*
		// node — which is not the `*` and so joins with a space.
		//
		// The unsplit expansion is the one an assignment's right-hand side
		// already goes through, and it answers this where the answer
		// belongs: `$*` joins on IFS there, `$@` and `${a[@]}` rejoin on the
		// dialect's separator, and the nested node is the one consulted.
		// Marks kept, because the caller decides whether they come off — a
		// `[[ … ]]` operand that goes on to match needs them.
		return r.tildeFlagFields(s, head, []string{r.wordTextGlobMarked(e.Arg)}), true
	}
	// Unquoted, so the word's own metacharacters are live and its quoted
	// ones are not — which is a distinction only the marked form can carry,
	// and expandWord drops it. Both halves of that were wrong against all
	// six shells: `${u:-"X[a-b]y"}` globbed where every one of them prints
	// the seven characters, and `X${u:-[a-b]}y` matched the operand alone
	// where every one of them matches the whole word (#1500).
	//
	// So the fields go back marked and the enclosing word matches them, in
	// the one place it matches every other field.
	defer r.splittingTheSubstitutedWord(s, sp)()
	fields := r.tildeFlagFields(s, head, r.expandWordEscaped(e.Arg))
	// And the boundaries its own blanks leave at either end, which the
	// fields cannot carry: `x${u:- p }y` is three words. See
	// substitutedWordEdges.
	r.listEdges = r.substitutedWordEdges(e.Arg)
	r.keepAnExpansionsEdges(r.lastWordEdges)
	return fields, true
}

// keepAnExpansionsEdges adds the boundaries an *expansion* inside the word a
// `-` or `+` substituted left at the word's ends, where the dialect keeps
// them. substitutedWordEdges has already added the ones the word's own
// literal text left, which every column keeps.
//
// Measured 2026-10-03 with `v=' p '` and `f` printing `<%s>` per argument:
//
//	                      bash 5.3, 3.2   dash   ksh93u+   ash 1.37   zsh shwordsplit
//	f x${u:-$v}y          <x><p><y>       same   same      same       <xpy>
//	f x${u:- $v}y         <x><p><y>       same   same      same       <x><py>
//	f x${u:-$v }y         <x><p><y>       same   same      same       <xp><y>
//	f x${u:-a$v}y         <xa><p><y>      same   same      same       <xa><py>
//	w=1; f x${w:+$v}y     <x><p><y>       same   same      same       <xpy>
//
// So zsh keeps a boundary an expansion leaves inside the word (`a$v`) and
// drops the ones it leaves at the word's ends, and the other five keep them
// all. Asked only where an expansion left one, since a literal edge is kept
// everywhere. See Semantics.SubstitutedWordKeepsAnExpansionsEdges.
func (r *Runner) keepAnExpansionsEdges(w wordEdges) {
	produced := w.lead && !w.leadWritten || w.trail && !w.trailWritten
	if !produced || !r.ask(r.sem().SubstitutedWordKeepsAnExpansionsEdges,
		"keeping the boundary an expansion leaves at the end of a substituted word") {
		return
	}
	r.listEdges.lead = r.listEdges.lead || w.lead
	r.listEdges.openEnd = r.listEdges.openEnd || w.trail
}

// substitutedWordEdges is the boundary the literal text at either end of a
// substituted word leaves when it splits: a word opening on IFS white space
// finishes the field in front of the expansion, and one closing on a
// separator opens the field behind it. These are the edges an unquoted `$v`
// holding the same text leaves (interp/splitawayedge.go), read off the
// word's own literal ends, since only those are split here.
//
// Measured 2026-10-03, `printf '<%s>' x${u:- p }y` and the rest:
//
//	                      bash 5.3   dash   zsh shwordsplit   zsh
//	x${u:- p }y           x p y      x p y  x p y             `x p y` one
//	x${u:-p }y            xp y       xp y   xp y
//	x${u:- p}y            x py       x py   x py
//	x${u:- }y             x y        x y    x y
//	x${v:+ p }y, v=1      x p y      x p y  x p y
//	v=' p '; x${u:-$v}y   xpy        x p y  xpy
//
// The last row is not this: the blanks there are a nested expansion's, not
// the word's own, and are left as they were.
func (r *Runner) substitutedWordEdges(w *syntax.Word) listEdges {
	if w == nil || len(w.Spans) == 0 {
		return listEdges{}
	}
	ifs, set := r.ifs()
	var edges listEdges
	first, last := w.Spans[0], w.Spans[len(w.Spans)-1]
	if r.splitWordLiterals.splits(r, first, first.Value) && leadingSeparatorEdge(first.Value, nil, ifs, set) {
		edges.lead = true
	}
	if t := last.Value; t != "" && r.splitWordLiterals.splits(r, last, t) {
		// The split's own answer, because whether a closing separator is
		// absorbed or writes an empty field is the dialect's: zsh's
		// `x${u:-p:}y` under `IFS=:` is `xp`, `y` with the field written.
		_, edges.openEnd = r.splitFieldsAskEdge(t, nil, ifs, set)
	}
	return edges
}

// splittingTheSubstitutedWord arms the literal text of the word a `-` or `+`
// is about to substitute for field splitting, and returns the disarm.
//
// The fields the word produces are its own — a nested `"$@"` keeps its
// boundaries, and that part is unanimous. What the panel splits on is the
// text the *word itself* was written with: `set -- a b; v=x; printf "[%s]"
// ${v:+"$@" "$@"}` is four fields in bash 5.3.20, ksh93u+ and dash and was
// three here, and `${v:+p q}` is two there and was one here. Under `IFS=:`
// each is three and one in every column, which is what says it is the split
// and not the boundaries: the word is expanded and the result is split
// exactly as `$w` holding the same text would be.
//
// Quoted text inside the word is not split — `${v:+"p q"}` is one field
// everywhere — so this is armed per span in the loop that walks the word
// rather than over the fields it came to, where the two are no longer
// distinguishable.
//
// The answer is the axis an ordinary unquoted expansion is split by, read
// through the same flag: zsh, which does not split one, does not split this,
// and an assignment's right-hand side does not reach the question at all.
func (r *Runner) splittingTheSubstitutedWord(s syntax.Span, sp splitPolicy) func() {
	if s.Quoting != syntax.Unquoted || sp == splitNever {
		return func() {}
	}
	saved := r.splitWordLiterals
	r.splitWordLiterals = splitLiterals{on: true, answer: splitFlagAnswer(s, sp, r.sem().SplitParamExpansion)}
	return func() { r.splitWordLiterals = saved }
}

// splitLiterals is what splittingTheSubstitutedWord arms: whether the literal
// text of the word being expanded splits, and by which answer.
type splitLiterals struct {
	on     bool
	answer Answer
	// evenQuoted splits a literal span whose quoting is the *enclosing*
	// word's rather than its own. Only an `(A)` assignment arms it, and only
	// where the whole expansion was written inside quotes: the operand's
	// spans inherit that quoting, so without this `"${(A)=u=x y}"` would
	// store one element where zsh 5.9.2 stores two. It is off for every
	// other caller, where the span's quoting is the span's own.
	//
	// The cost is the one shape the span model cannot tell apart —
	// `"${(A)=u="x y"}"`, quotes inside a quoted expansion — which this
	// splits and that shell does not. See interp/arrayassignflag.go.
	evenQuoted bool
}

// splits reports whether this span's text is literal text of an armed word
// holding a separator, and the dialect splits it.
//
// The axis is asked only where the two readings differ — text with no
// separator in it is one field either way — which is the guard
// expansionResult puts in front of the same question.
func (sl splitLiterals) splits(r *Runner, s syntax.Span, text string) bool {
	if !sl.on || s.Kind != syntax.Literal {
		return false
	}
	if s.Quoting != syntax.Unquoted && !sl.evenQuoted {
		return false
	}
	ifs, _ := r.ifs()
	if !containsAnyOf(text, ifs) {
		return false
	}
	return r.ask(sl.answer, "splitting the word a `-` or `+` substituted")
}

// withoutGlobbing suspends pathname expansion for one nested expansion, and
// returns the restore. The contexts that want it are the ones where a word
// substitutes as text rather than as a pattern: a quoted `:-` word, an
// operand that is an arithmetic expression, and every word read through
// expandWordNoSplit.
//
// Not `set -f`, which is the same effect and a different fact: that one is an
// option the script chose and `$-` reports it, and borrowing it made `$-`
// answer for a flag this had flipped underneath it.
func (r *Runner) withoutGlobbing() func() {
	saved := r.globSuspended
	r.globSuspended = true
	return func() { r.globSuspended = saved }
}

// paramSource is the value an expansion starts from and whether it was set at
// all, before any operator is applied.
//
// Shared with the two field-level questions below, so that "was it set" is
// asked in one place. Answering it twice is how the joined and the split paths
// would come to disagree about the same expansion.
func (r *Runner) paramSource(e *syntax.ParamExpr) (value string, set, subscript bool) {
	if v, st, sub, ok := r.heldSource(e); ok {
		return v, st, sub
	}
	if readsTheStoreOnly(e) {
		// The one read this node gets is a question about the **store**, so
		// the value's producer is not run for it. Here rather than at either
		// caller because the hold above is what makes the two callers one
		// read: a mark on the reader that happens to go first would decide
		// it for the reader that comes second. See Runner.askTheStoreOnly
		// (#3121).
		defer r.askTheStoreOnly()()
	}
	value, set, subscript = r.readParamSource(e)
	r.holdSource(e, value, set, subscript)
	return value, set, subscript
}

// readsTheStoreOnly reports whether every question this expansion will put to
// its parameter is answered by the store alone.
//
// One shape: the colon-less `+`. It answers its operand when the parameter is
// unset and the empty string when it is set, so the value is never in the
// result and never in the test either — where the colon form's test is
// "unset **or empty**", which is a question about the value. See
// Runner.askTheStoreOnly for the panel the pair was measured against.
//
// A length is deliberately not here, and that is the row that keeps this from
// being "the value is not returned": `${#x}` runs the hook in the shell being
// matched, having asked the producer for a value only to count it.
func readsTheStoreOnly(e *syntax.ParamExpr) bool {
	return e.Op == syntax.ParamAlternate && !e.Colon && !e.Length &&
		e.Inner == nil && !e.Indirect
}

// readParamSource is paramSource with the hold off: the read itself.
func (r *Runner) readParamSource(e *syntax.ParamExpr) (value string, set, subscript bool) {
	if e.Inner != nil {
		// An expansion standing where a name would. Its fields are joined
		// here because this is the scalar view; the list view is
		// nestedFields, and both go through nestedWords so the two cannot
		// come to different values.
		words, iset, _ := r.nestedWords(e)
		return strings.Join(words, r.ifsFirst(r.ifs())), iset, false
	}
	// A name reference aimed at the *whole* of an array is the expansion it
	// names, so the node becomes that expansion and everything below answers
	// it. Ahead of the subscript branch because the rewrite is what puts the
	// subscript there. See Runner.namerefAimedAtTheWholeArray.
	if aimed, ok := r.namerefAimedAtTheWholeArray(e); ok {
		if bracedValue, bracedSet, is := r.bracedWholeArrayReference(e, aimed); is {
			return bracedValue, bracedSet, true
		}
		e = aimed
	}
	if e.Index != nil {
		if elems, ok := r.arraySubscript(e); ok {
			// nil rather than empty is what says the element was not there:
			// an element holding "" is set, and `${a[0]:-d}` has to tell the
			// two apart.
			//
			// The separator is the same question the two word-level callers
			// ask, and this is the third place that was answering it with a
			// hard space. It is what a here-document body reaches: the body
			// is lexed as double-quoted text and expanded span by span, so a
			// whole-array subscript in one arrives here rather than at
			// expandAt, and `IFS=-; a=(x y z); cat <<E` printed `x y z`
			// where zsh prints `x-y-z`. A single element joins with nothing,
			// so every `${a[0]}` is unaffected by construction.
			return r.joinUnsplit(e, elems), elems != nil, true
		}
	}
	// A name reference aimed at an *element* — `typeset -n r="a[2]"` — is
	// read here rather than at the store, because the subscript is
	// arithmetic and the store may not reach it. See
	// Runner.namerefReadsAnElement, where the split is written down. Ahead
	// of the special parameters because a reference is never one of them.
	if v, iset, element := r.namerefReadsAnElement(e.Name); element {
		return v, iset, false
	}
	if v, iset, outward := r.outwardPlainRead(e.Name); outward {
		return v, iset, false
	}
	// A special parameter supplies a *value*; it does not skip the operators.
	// Returning here was a bug: `${1##*/}` left its argument untouched,
	// because the positional parameter answered and the trim never ran.
	value, set = r.specialParam(e)
	if !set {
		value, set = r.getVar(e.Name)
	}
	if e.Name == "!" && r.lastBackgroundPidIsUnset() {
		// `$!` before anything has been started is *unset* in four of the
		// five columns rather than set and empty, and in three of those four
		// `set -u` is fatal about it. Asked here rather than in specialParam
		// because that
		// function's bool says "this is a parameter and not a variable" —
		// three other callers read it that way — and answering false would
		// send `$!` off to look for a variable of that name.
		//
		// A node *written* as an indirection cannot reach this — `${!x}`
		// parses with the name `x` and the indirect flag set, so the name
		// here is never `!` for one, and a `!e.Indirect` clause was written
		// and was dead. The target of an indirection does reach it, on a node
		// this shell built rather than one the parser read: `v='!'; ${!v}`
		// resolves the target `!` here and gets the same answer the written
		// `$!` gets, which is the point of reading the resolved text as the
		// expansion it spells (#3213).
		set = false
	}
	return value, set, false
}

// yieldsTheArray reports whether one of the four conditional expansions came
// to the parameter rather than to its word.
//
// The mirror of substitutedWordFields, and needed for the same reason:
// `"${a[@]-${a[@]}}"` on a set array is the *array*, and it keeps its fields
// exactly as `"${a[@]}"` does. Without this it fell to the scalar path and
// came back as one joined string.
//
// All four of `-`, `=`, `?` and `+` have the same two outcomes — the word or
// the parameter — so all four belong here. `=` and `?` were missing, and both
// silently joined: `"${a[@]:=d}"` and `"${a[@]:?e}"` on a two-element array
// were one field holding `one two` where every shell with arrays gives two,
// and the bare-name spellings followed them down. Nothing failed, because a
// joined array is a plausible string; the field count is the only tell, which
// is why the tests count fields rather than compare text.
//
// The direction differs by operator and that is the whole content of the
// switch. `-`, `=` and `?` substitute their word exactly when the test fires,
// so the parameter is what is left when it does not. `+` is the other way
// round — it substitutes the word when the test does *not* fire — and a fired
// `+` yields nothing rather than the word, which the array path answers with
// no fields at all.
//
// `=` and `?` are only ever the parameter on the non-firing side, so their
// side effects stay where they are: a fired `=` still assigns down the scalar
// path and a fired `?` is still fatal there. Answering true for a fired `?`
// would take the array path and never raise the error — silently returning
// the array a script asked to be told was missing.
func (r *Runner) yieldsTheArray(e *syntax.ParamExpr) bool {
	switch e.Op {
	case syntax.ParamDefault, syntax.ParamAssign, syntax.ParamError:
		return !r.testFires(e)
	case syntax.ParamAlternate:
		if !r.testFires(e) {
			return false
		}
		// A fired `+` yields **nothing**, and the list path answers that
		// with no fields at all — which is right exactly when the list has
		// none. One reading of the colon test fires on a list that still
		// has elements (Semantics.WholeArrayColonTest, the first-element
		// one), and there the shell answers with the scalar path's one
		// empty field rather than with the elements: measured 2026-09-18,
		// `a=("" c); n "${a[@]:+y}"` is `1:<>` in ksh93u+ where this
		// returned the two elements. Sending it down the array path was
		// safe only while a fired `+` implied an empty list, which was the
		// assumption before that axis existed.
		elems, _, ok := r.wholeListElements(e)
		if ok && len(elems) == 0 && r.sem().AFiredAlternateOnAnEmptyListIsOneField == Yes {
			// The scalar path's one empty field, in the dialects that give
			// one. See Semantics.AFiredAlternateOnAnEmptyListIsOneField.
			return false
		}
		return !ok || len(elems) == 0
	}
	return false
}

// testFires reports whether the `-`/`+` test fires: unset, or unset-or-empty
// when a colon was written. The same rule expandParam applies, from the same
// source, so the joined and the split paths cannot disagree.
func (r *Runner) testFires(e *syntax.ParamExpr) bool {
	value, set, _ := r.paramSource(e)
	return r.conditionalFires(e, value, set)
}

// conditionalFires is the test the four conditional operators share: unset,
// or unset-or-empty where a colon was written.
//
// One function because the joined path and the split path both ask it, and
// because the colon-less form asks a Semantics axis that the colon form must
// not — see listOfNoPositionalsIsSet.
func (r *Runner) conditionalFires(e *syntax.ParamExpr, value string, set bool) bool {
	if r.bareSubscriptSecondReadRefuses(e) {
		// A second read of a subscript that named the bare element, landing
		// anywhere else, refuses whatever the element holds. See
		// Semantics.ErrorOperatorReadsABareSubscriptAgain and
		// Semantics.AssignOperatorStoresWhereTheReadLanded.
		return true
	}
	if e.Colon {
		if fires, answered := r.wholeListColonFires(e, value, set); answered {
			// A whole list is not one value, and what the colon reads of it
			// splits the panel three ways. See wholeListColonFires, which is
			// asked only where the three readings differ (#3425).
			return fires
		}
		return !set || value == ""
	}
	if !r.errorOperatorSeesTheElement(e) {
		// One column's colon-less `?` reaches only the element a *bare* read
		// of the name means, so brackets pointing anywhere else leave it
		// quiet however absent that element is. See
		// errorOperatorSeesTheElement, where the controls are — the same
		// shell's `-` and `+` do see the element, and its `${nope[0]?m}`
		// refuses exactly as `${nope?m}` does.
		return false
	}
	if set && r.declaredOnlyCompoundIsUnset(e) {
		return true
	}
	return !r.listOfNoPositionalsIsSet(e, r.emptyWholeArrayIsSet(e, set))
}

// declaredOnlyCompoundIsUnset says the parameter is a whole array or table a
// declaration's letters made and nothing has written to, in the mode where a
// valueless declaration leaves its name unset. Measured 2026-10-01 on zsh
// 5.9.2: `setopt typesettounset; typeset -a b; echo "[${b+set}]"` is `[]`
// with the shell's own arrays, where this answered `[set]` and only a
// `ksharrays` beside it had made the two agree (#5157). See
// Semantics.DeclaredNameWithoutValueIsEmpty.
func (r *Runner) declaredOnlyCompoundIsUnset(e *syntax.ParamExpr) bool {
	if r.sem().DeclaredNameWithoutValueIsEmpty != No || !r.attrHas(e.Name, attrDeclaredOnlyCompound) {
		return false
	}
	if e.Index != nil && !wholeArraySubscript(r.subscriptText(e.Subscript())) {
		return false
	}
	if a, ok := r.assocsLookup(e.Name); ok {
		return len(a) == 0
	}
	a, ok := r.arraysLookup(e.Name)
	return ok && a.Len() == 0
}

// emptyWholeArrayIsSet resolves Semantics.EmptyArrayIsSet for one colon-less
// conditional, and leaves every other parameter as it found it.
//
// Three guards, and each is a place the panel agrees:
//
//   - the subject has to be the **whole** array. `${a[0]+S}` is one element
//     and a missing element is unset in every column.
//   - the array has to exist and have **no elements**. One holding a single
//     empty string is set everywhere, which is why this counts them rather
//     than reading the joined value — the two join to the same bytes.
//   - the colon form never gets here, for listOfNoPositionalsIsSet's reason:
//     it fires on the empty value whichever way the set-ness is answered,
//     and `${a[@]:-D}` is `D` in all four columns.
func (r *Runner) emptyWholeArrayIsSet(e *syntax.ParamExpr, set bool) bool {
	if !set || e.Index == nil {
		return set
	}
	// The source this test is about has usually read the subscript already,
	// and what it came to settles the question without the word: a subscript
	// that named something, or that named nothing an array could hold, is not
	// an array with no elements however it is spelled. Asked first because
	// spelling it means expanding the subscript's word a second time, and
	// expanding a word starts a span — which lets go of what this one held,
	// so the expansion went on to read its subscript a third time. That was
	// a third of `${A[$k]-}`, which a plugin writes wherever it reads a table
	// it does not know the keys of (#6423).
	if elems, ok, held := r.heldSubscript(e); held && (!ok || len(elems) > 0) {
		return set
	}
	if !wholeArraySubscript(r.subscriptText(e.Subscript())) {
		return set
	}
	elems, ok := r.arraySubscript(e)
	if !ok || len(elems) > 0 {
		return set
	}
	return r.ask(r.sem().EmptyArrayIsSet,
		"whether an array with no elements is a set parameter")
}

// listOfNoPositionalsIsSet resolves Semantics.PositionalListWithNoneIsSet for
// one colon-less conditional, and leaves every other parameter as it found
// it.
//
// Three guards, and each is a place the panel agrees:
//
//   - the parameter has to be `$@` or `$*` itself. A name with a subscript
//     that happens to be `@` is an array and answers elsewhere.
//   - there have to be **no** positional parameters. With any, all six
//     columns call the list set.
//   - the colon form never gets here, because it fires on the empty value
//     whichever way the set-ness question is answered. `${@:=abc}` is
//     refused in all six (#1541) and needs no axis to be.
func (r *Runner) listOfNoPositionalsIsSet(e *syntax.ParamExpr, set bool) bool {
	if !set || len(r.params()) > 0 || e.Subscript() != nil ||
		(e.Name != "@" && e.Name != "*") {
		return set
	}
	return r.ask(r.sem().PositionalListWithNoneIsSet,
		"whether `$@` with no positional parameters is a set parameter")
}

// expandAssignValue expands the value of an assignment.
//
// An assignment is a tilde context and is not a splitting or a globbing one:
// `PATH=~/bin` expands, `n=*` stores the character, and `IFS=:; x=$y` with
// `y=a:b` stores `a:b` rather than `a b`. Sending it through the ordinary word
// pipeline did all three wrong — the fields were split and rejoined on a
// space, and a value that looked like a pattern was replaced by the directory
// listing.
//
// Array elements are not this: `a=(*.txt)` does glob, because each element is
// an ordinary word.
func (r *Runner) expandAssignValue(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	// Ahead of the tilde, colon-tilde and `=cmd` passes, which rewrite
	// unquoted literals, and a word that is one arithmetic expansion has none.
	if v, ok := r.plainArithValue(w); ok {
		return v
	}
	// And a value that is only plain text, bare reads and their lengths,
	// which none of the passes below would change. See plainassign.go.
	if v, ok := r.plainAssignValue(w); ok {
		return v
	}
	// The colon closes this word's leading tilde prefix as well as opening
	// the ones expandColonTildes answers for — `foo=~:~` is two homes in
	// every column — so the assignment road names its own set.
	//
	// On a copy, as every road that rewrites a word's head is: the value is
	// the program's, and `f() { x=~/q; }` read the first call's home on
	// every later call (#6433). assignValueEquals copies for itself.
	w = spansCopiedForTildes(w)
	r.expandTildeIn(w, tildeEndsAtASlashOrColon)
	r.expandColonTildes(w)
	w = r.assignValueEquals(w)
	return r.wordTextUnsplit(w, nil, false, true)
}

// expandAssignValueMarked is the same one word, the same one pass, with the
// glob marks left **in** — expandAssignValue's road, read the way
// wordTextGlobMarked reads an ordinary word.
//
// The one caller is the assignment that goes on to match against the
// filesystem, under the option behind
// [Semantics.ScalarAssignmentValueIsGlobbed]. It needs the marked form for
// the reason expandWordEscaped gives: an unmarked field has lost the
// difference between an asterisk a script wrote and one a parameter held, so
// `a='*.txt'` and `v='*.txt'; a=$v` would match where neither of them does.
func (r *Runner) expandAssignValueMarked(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	w = spansCopiedForTildes(w)
	r.expandTildeIn(w, tildeEndsAtASlashOrColon)
	r.expandColonTildes(w)
	w = r.assignValueEquals(w)
	return r.wordTextUnsplit(w, nil, true, true)
}

// expandColonTildes expands the tildes only an assignment has: one after each
// unquoted colon, which is what makes `PATH=~/bin:~/sbin` and `M=a:~/b` work.
// Unanimous across the panel.
//
// The same limits as the leading tilde: `~user` is the user database's answer
// through Runner.UserHomeDir, and a tilde whose segment runs off the span into
// an expansion is left as written — `a:~$x` keeps its tilde in
// three of the four shells, and the fourth's answer needs the expansion's
// value, which does not exist yet.
func (r *Runner) expandColonTildes(w *syntax.Word) {
	// The home is read on the first colon-tilde in the word and not before
	// it. This is the second of the two roads a written `~` takes to a home —
	// Runner.tildeSplit is the other — and it asks the same question, so
	// asking it for every `x=1` would report an unanswered axis against a
	// value with no tilde in it. See interp/cachedhome.go.
	var home string
	var read, ok bool
	for i := range w.Spans {
		s := &w.Spans[i]
		if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted {
			continue
		}
		v := s.Value
		if !strings.Contains(v, ":~") {
			continue
		}
		if !read {
			home, ok = r.homeForAWrittenTilde()
			read = true
		}
		if !ok {
			return
		}
		var b strings.Builder
		for j := 0; j < len(v); j++ {
			b.WriteByte(v[j])
			if v[j] != ':' || j+1 >= len(v) || v[j+1] != '~' {
				continue
			}
			// The segment runs to the next slash or colon; hitting the end
			// of the span only counts as an end when nothing follows it.
			k := j + 2
			for k < len(v) && v[k] != '/' && v[k] != ':' {
				k++
			}
			terminated := k < len(v) || i == len(w.Spans)-1
			if !terminated {
				// The segment runs on into a quote or an expansion, which the
				// dialect that reads a name through one resolves once the
				// value is expanded. See tildeThroughMark.
				if !r.ask(r.sem().TildePrefixStopsAtAQuoteOrAnExpansion,
					"a tilde prefix carrying a quote or an expansion") && !r.unspecified {
					if r.sem().TildeNameEndsOnlyAtAWrittenSlash != Yes {
						b.WriteString(tildeThroughColonMark)
						continue
					}
					// The name ends only where the word writes its end, as
					// it does for a leading tilde. Measured 2026-10-03 on
					// ksh93u+ with `u=/x` and `HOME=/H`: `v=a:~$u` is
					// `a:~/x`, `v=a:~\/x` is `a:~/x` and `v=a:~"/x"` is
					// `a:/H/x`. See writtenTildeHead.
					h := r.writtenTildeHead(w.Spans[i:], j+1, tildeEndsAtASlashOrColon)
					if !h.through {
						continue
					}
					b.WriteString(tildeThroughWrittenMark)
					if h.endSpan > 0 {
						end := &w.Spans[i+h.endSpan]
						end.Value = end.Value[:h.endOff] + tildeThroughEndMark + end.Value[h.endOff:]
					}
				}
				continue
			}
			switch v[j+2 : k] {
			case "":
				b.WriteString(home)
				j = k - 1
			case "+", "-":
				// The same pair the leading position takes, in the same
				// dialects: `PATH=~+/bin:~-/bin` names both directories.
				if dir, ok := r.tildeDirVar(v[j+2 : k]); ok {
					b.WriteString(dir)
					j = k - 1
				}
			default:
				// And a name, through the lookup the leading position
				// uses. Unanimous: `x=a:~root:~root/b` is `/var/root`
				// twice in bash 5.3.20, ksh93, dash and zsh 5.9.2, and
				// BusyBox ash names its own root's home (#5646).
				dir, _, ok, miss := r.tildeSplit(v[j+1 : k])
				if ok {
					b.WriteString(dir)
					j = k - 1
				} else if r.refuseTilde(miss) {
					return
				}
			}
		}
		s.Value = b.String()
	}
}

// expandAt handles `$@`, the only expansion that produces several fields by
// itself. Quoted, it is one field per parameter, each keeping its own spaces;
// with no parameters it is *zero* fields, which is why `set -- "$@"` is safe
// on an empty list and `set -- "$*"` is not.
// head has the same meaning it has for expandSpan, and reaches the elements
// through tildeFlagElements: only the first of them can be denied a head, the
// rest are fields of their own.
func (r *Runner) expandAt(s syntax.Span, sp splitPolicy, head bool) ([]string, listMarks, bool) {
	// The hold belongs to one span and is consumed by the scalar path this
	// function falls through to. Cleared here so that a span nothing fell
	// through for cannot leave one behind for a later expansion of the same
	// node — a `for` loop expands one node many times, and a value from the
	// wrong pass is exactly the silent kind of wrong.
	r.forgetSpanHolds()
	// And the marks the unquoted list path leaves for this one, for the same
	// reason: they belong to the expansion this call is about, and a set left
	// over from an earlier one would say a field is a null that is not, or
	// put a boundary beside a list whose split had none.
	r.listNulls, r.listEdges = nil, listEdges{}
	// No arming here, and it is a measurement rather than an omission: every
	// one of this function's four callers arms around the *pair* it makes
	// with expandSpan, because the two are siblings and a hold opened inside
	// one of them is gone before the other reads. An arm added here as well
	// is an equivalent mutant — removing it killed no test and moved no count
	// in any of the seven columns. See subscriptSubstHold (#3240).
	//
	// The same rewrite the scalar path makes, made first: the shapes below
	// are read off the node, and a node still carrying a subscript nothing
	// is going to read would be answered as `$a[@]` rather than as `$a`
	// followed by three characters. See baresubscript.go.
	s, tail := r.unreadBareSubscript(r.indirectionReadAsTheSubscriptFlag(s))
	savedLive, savedHead, savedWritten := r.liveMarksFor, r.liveMarksAtHead, r.marksWrittenFor
	if sp != splitNever {
		// Only where the fields are going on to be words; see liveMark.
		r.liveMarksFor, r.liveMarksAtHead, r.marksWrittenFor = s.Param, head, nil
	}
	parts, ok := r.expandAtList(s, sp, head)
	r.liveMarksFor, r.liveMarksAtHead, r.marksWrittenFor = savedLive, savedHead, savedWritten
	if ok {
		marks := listMarks{nulls: r.listNulls, edges: r.listEdges}
		r.listNulls, r.listEdges = nil, listEdges{}
		if r.substitutedWordSplit == s.Param {
			// The word that substituted was split as it expanded. See
			// substitutedWordFields.
			r.substitutedWordSplit = nil
			marks = listMarks{}
		} else if splitFlagOn(s, sp) {
			// `${=a[@]}` joins the list and splits the string, so the
			// elements are gone before the marks could mean anything —
			// edges included, since what the flag splits is one string and
			// the word loop asks the scalar path about its ends.
			//
			// An empty element is joined like any other, though, and that
			// is measured: with `IFS=:` and `b=(x '' y)`, unquoted `${=b}`
			// is the three words `x`, nothing and `y` in zsh 5.9.2 — the
			// join `x::y` split on a separator that is not white space —
			// where dropping the empty element first left two. Under a
			// white-space IFS the two runs of it are one and the empty goes
			// either way (#5312).
			marks = listMarks{}
			parts = r.splitFlagFields(s, sp, parts)
		}
		if tail != nil {
			text, _ := r.bareSubscriptText(tail, sp)
			// Onto the last field, which is the one still open for whatever
			// follows the expansion — and a field of its own where the
			// expansion produced none, since the brackets are text and text
			// makes a word whether or not anything expanded in front of it.
			if len(parts) == 0 {
				parts, marks = []string{text}, listMarks{}
			} else {
				parts[len(parts)-1] += text
				// The brackets are text in the word, so the field they
				// landed in is no longer a null the shells remove — and
				// the open end the split left is where they landed rather
				// than a boundary in front of them.
				//
				// **Two deliberate survivors, on one argument.** No dialect
				// reaches this with a marked field or with an edge, and a
				// mutant striking either line out survives on purpose: a
				// bare name is the list only in the grammar where the
				// brackets after it are a *subscript*, so the tail and what
				// the list path leaves have no shape in common. They stay
				// because the two are decided in different files and a
				// later grammar that put them together would lose a word
				// (the mark) or join one across a gap (the edge). Stated
				// once for both, because they are the same claim about the
				// same unreachable pair — see interp/splitawayedge.go.
				marks.edges.openEnd = false
				if len(marks.nulls) == len(parts) {
					marks.nulls[len(marks.nulls)-1] = false
				}
			}
		}
		return parts, marks, true
	}
	if !splitFlagOn(s, sp) {
		return nil, listMarks{}, false
	}
	// A `${=spec}` on one of the scalar shapes. It is answered here rather
	// than by the word loop because the loop splits an unquoted result only,
	// and this flag reaches through the quotes: `"${=v}"` on `a b` is two
	// fields. The value itself is the scalar path's, unchanged — expandSpan
	// is exactly the call the loop would have made — so the flag adds the
	// splitting and nothing else.
	text, _ := r.expandSpan(s, sp, head)
	return r.tildeFlagElements(s, head, r.splitFlagFields(s, sp, []string{text})), listMarks{}, true
}

// expandAtList answers the expansions that yield a list of fields on their
// own. See expandAt, which is the entry point and applies `${=spec}` to
// whatever this returns.
func (r *Runner) expandAtList(s syntax.Span, sp splitPolicy, head bool) ([]string, bool) {
	if s.Kind != syntax.ParamExp || s.Param == nil {
		return nil, false
	}
	if s.Param.RefusedAtExpansion != nil {
		// A carried parse failure is not a shape either, and for a stronger
		// reason: the word was refused before the reading that would have
		// said which shape it is. Left to the scalar path, which writes it.
		return nil, false
	}
	if s.Param.Bad {
		// An expansion the grammar could not read is not a shape at all, so
		// none of the shapes below applies to it. Left to the scalar path,
		// which reports it.
		//
		// This has to come before the subscript test: a Bad node still
		// carries the `[@]` that was read before the operator failed, the
		// array shape matched on it, and `${a[@]@Q}` under a dialect without
		// the family answered with the plain elements at status 0 where the
		// shell it claims to be calls it a bad substitution.
		return nil, false
	}
	if !r.namesTheOtherArray(s.Param) || r.refusesAListAsAName(s.Param) || r.refusesANestedNonName(s.Param) {
		return nil, true
	}
	if read, ok := r.nestedOperatorText(s.Param); ok {
		// The inner's text read as the inside of this `${…}`. See
		// nestedOperatorText.
		if read == nil {
			return nil, true
		}
		r.reevalDepth++
		defer func() { r.reevalDepth-- }()
		as := s
		as.Param = read
		// Not a list shape, and then the scalar path answers it, reading the
		// text again by the same route.
		return r.expandAtList(as, sp, head)
	}
	if refused, empty := r.undeclaredIndirection(s.Param); refused {
		return nil, true
	} else if empty {
		// Left to the scalar path, which answers it with nothing.
		return nil, false
	}
	r.referredToParameter(s.Param.Name)
	if r.refuseAbsentParameter(s.Param) {
		// Before every shape below, because the shape that loses the read is
		// the subscript one: `${jobstates[x]}` is answered here with no
		// fields at all and never reaches the scalar path, so a test placed
		// where a value is fetched never sees it. See absentparam.go.
		return nil, true
	}
	// A flag group changes what the whole expansion yields — how many
	// fields, joined with what — so a node that carries one is answered by
	// its own pipeline, before any of the shapes below are considered.
	if fields, ok := r.expandFlagged(s, sp, head); ok {
		return fields, true
	}
	e := s.Param
	// `${a[1].p}` names one member of the compound an element holds, and the
	// three pieces are one ordinary name once the subscript has a value. The
	// node is rewritten to that name, so every operator, length and
	// set-test below reads it exactly as it reads `${c.p}`. Ahead of every
	// shape because none of them is about this one — including the bare-array
	// rewrite, which would otherwise hand `${a[1].p}` the `[@]` of an array.
	// See interp/subcompound.go.
	if named, ok := r.elementMemberAsAName(e); ok {
		e = named
	}
	// `${e[k]}` through a reference aimed at `a[x]`, in the column where that
	// is `${a[x][k]}`: the node becomes the chain, and the span with it, so
	// a conditional's test below reads the chain too. See
	// interp/namerefelementread.go (#7366).
	if chain, ok := r.elementReadThroughAnElementReference(e); ok {
		e = chain
		s.Param = chain
	}
	// `${+name}` is a count of set-ness and not a value, so none of the
	// shapes below applies to it — and this stands in front of the bare-array
	// rewrite in particular, which would otherwise turn `${+a}` into
	// `${+a[@]}` and answer with one field per element.
	if setTestAnswers(e) {
		defer r.askWhetherSet(e)()
		_, set, _ := r.paramSource(e)
		return []string{setTestResult(set)}, true
	}
	// `${!name[@]}` is the subscript listing, and only in that exact
	// spelling: the whole-array subscript, written, with nothing after it.
	// Anything else carrying a `!` and a subscript is the ordinary
	// indirection, which is the scalar path's.
	//
	// Two shapes fell into the listing that are not it. An operator after the
	// listing puts the `!` back to being an indirection in bash and makes the
	// whole expansion a bad substitution in ksh93 — see
	// Semantics.OperatorAfterTheSubscriptListingIsBad for the table. And
	// **one** subscript never was a listing in either: `a=(p q); ${!a[0]}` is
	// empty in bash — `a[0]` is `p`, and `p` is unset — and `a[0]` in ksh93,
	// where it answered `0 1` here, the subscripts of an array nobody asked
	// to list.
	//
	// Ahead of the two rewrites below because it is a question about what was
	// *written*: bareArrayAsList gives a bare array name the `[@]` its
	// dialect means by it, and the refusal is the written spelling's alone —
	// measured, ksh93 answers `${!b#o}` on an array with `b` and refuses
	// `${!b[@]#o}`.
	if e.Indirect && e.Index != nil && ((!r.wholeArrayIndex(e) && !dotRanged(e)) || e.Op != syntax.ParamNone) {
		if r.wholeArrayIndex(e) {
			// The listing's own spelling with an operator after it, which is
			// the shape the two shells disagree about.
			if r.ask(r.sem().OperatorAfterTheSubscriptListingIsBad,
				"an operator written after `${!name[@]}`") {
				r.reportBadSubstitution(e)
				return nil, true
			}
			if r.unspecified {
				return nil, true
			}
		}
		// The scalar path, where `!` means what it means in every other
		// expansion. It already reads a name reference first, asks
		// IndirectionYieldsName, and looks the resolved text up.
		return nil, false
	}
	// `${!v}` whose text names the positional parameters or the whole of an
	// array is that expansion, fields and all: the node becomes the target
	// and every rewrite below acts on it, exactly as it would on the written
	// spelling. See Runner.indirectAimedAtAList, which holds the panel — a
	// scalar read joins, and an element holding a space is what that loses.
	//
	// Ahead of the three rewrites below because the target is what they are
	// about: a text of `@` wants positionalsAsList and a text of `a[@]` wants
	// the array path, and neither is reachable off a node still named `v`.
	if aimed, ok := r.indirectAimedAtAList(e); ok {
		e = aimed
	}
	// A name reference aimed at the whole of an array is that array's
	// expansion, fields and all — the same rewrite the scalar path makes, and
	// here for the half that decides the field count. Only for the **bare**
	// spelling: `${r}` is a scalar read of the reference and `$r` is the
	// splice. See Runner.namerefSplicesItsArray.
	if aimed, ok := r.namerefSplicesItsArray(e); ok {
		e = aimed
	}
	// A bare array name is the *array* in one dialect, so the node is given
	// the subscript that says so and the array path below answers it. See
	// bareArrayAsList for why that is a rewrite rather than a path of its own.
	if listed, ok := r.bareArrayAsList(e, s, sp); ok {
		r.liveMarksFollow(e, listed)
		e = listed
	}
	// `$@` and `$*` under an operator are the *parameters*, one at a time,
	// and the same rewrite is what says so. See positionalsAsList.
	if listed, ok := r.positionalsAsList(e); ok {
		e = listed
	}
	// `${!prefix@}` and `${!prefix*}` yield the *names* that begin with the
	// prefix, and the two spellings differ exactly as `$@` and `$*` do.
	if e.Prefix != 0 {
		// The prefix itself goes through a reference where its base is one:
		// `${!c.@}` over `typeset -n c=zz` lists `zz.a zz.b` in ksh93u+ and
		// listed nothing here, because no name begins with `c.`. The rewrite
		// is the prefix `c.` becoming `zz.`, which is the same split every
		// other member path takes. See Runner.compoundMemberThroughAReference.
		prefix := r.compoundMemberThroughAReference(e.Name)
		names := r.namesWithPrefix(prefix)
		if r.ask(r.sem().NamePrefixListingExcludesTheExactName,
			"a prefix listing leaving out the name that is the prefix") {
			// The *resolved* prefix, so that the name left out is one of the
			// names the listing could have held. Excluding the written `c.`
			// from a list of `zz.…` would be excluding nothing — and where
			// the prefix is a whole member, `${!c.n@}` would then answer
			// something `${!zz.n@}` does not. Measured: with the written name
			// here, the two spellings part on `zz.n`. What they agree on is
			// not yet ksh93's answer either; that is #3936, and it is the
			// same in both spellings, which is what this keeps true.
			names = withoutTheExactName(names, prefix)
		}
		ifs, set := r.ifs()
		if e.Prefix == '*' {
			joined := strings.Join(names, r.ifsFirst(ifs, set))
			if s.Quoting != syntax.Unquoted {
				return []string{r.globEscape(joined)}, true
			}
			return r.splitFieldsAskPlain(joined, ifs, set), true
		}
		if s.Quoting != syntax.Unquoted {
			return r.escapeAll(names), true
		}
		return names, true
	}
	// `${a[@]+word}` and `${a[@]-word}` substitute the *word*, and it keeps
	// its own fields: `"${a[@]+${a[@]}}"` is two fields for a two-element
	// array in all three shells that have arrays, not one joined string.
	// That is the whole point of the idiom — it is how a script expands a
	// possibly-empty array under `set -u` without collapsing it.
	//
	// Only when the word is what the expansion came to. When the *parameter*
	// is what it came to, the array path below is the one that gives its
	// fields.
	// A read **through** a reference with nothing to point at, in front of
	// the word a `-` substitutes. The scalar path in expandParam makes the
	// same refusal and every other operator reaches it there; this one pair
	// never does, because the word is expanded here and the parameter is
	// never read. Measured: `${u-D}` and `${u:-D}` are `u: no reference
	// name` in the refusing column exactly as `${u}` is, so the word behind
	// the operator does not stand in for the value — the same thing
	// Diagnostics.IndirectionUnaimedReference records for `${!u-DEF}`.
	//
	// Behind the prefix listing above, which is not a read through the
	// reference and answers nothing at 0 there. See
	// Diagnostics.NamerefUnaimedUse.
	if !e.Indirect {
		if aimless, unaimed := r.unaimedReferenceBase(e.Name); unaimed {
			r.refuseUnaimedReference(aimless, "")
			r.expandErr = true
			return nil, true
		}
	}
	if fields, ok := r.substitutedWordFields(s, sp, head); ok {
		return fields, true
	}
	// `${a[@]}` is one field per element for the same reason `"$@"` is one
	// per parameter: joining them would lose an element containing a space.
	// ParamSubstring as well as ParamNone: `${a[@]:1}` is a slice of the
	// *list*, not a substring of the elements joined together, and taking it
	// down the scalar path is what made it come back as the whole array.
	//
	// Only for `[@]` and `[*]`, though. `${a[0]:1}` names one element and is
	// a substring of it — slicing there is a one-element list with its first
	// element dropped, which is no field at all. The corpus caught that.
	// A nested expansion whose inner came to a list arrives here too, and by
	// the same route: what it stands for is a list of values, so everything
	// below — the slice, the element filter, the per-element operators, the
	// join and the splitting — is the same question it is for an array. See
	// listBase, which is the one place the two sources meet.
	//
	// A fired `${a[@]:=word}` in the dialect where it yields the list read
	// again is that list, fields and all, once the store has been made. See
	// Runner.storeThenReadTheWholeArray.
	if listed, stop := r.storeThenReadTheWholeArray(e); stop {
		return nil, true
	} else if listed != nil {
		e = listed
	}
	failedBefore := r.expansionHasFailed()
	elems, listed := r.listBase(e)
	if r.expansionFailedHere(failedBefore) {
		// The subscript would not expand, which has been said where it
		// failed. Everything below reads the subscript again — whether it
		// joins, whether it is a range — and each reading expands it again,
		// reporting the same failure a second time and running any
		// substitution in it twice (#5608).
		//
		// And whether or not listBase took the expansion as a list: deciding
		// that runs the operator's test, which reads the element, so a read
		// that ends the script has already done so by the time the answer is
		// no. Handing it on to the scalar path read it a second time there:
		// measured 2026-12-25 on ksh93u+ from a script file, `a=(1); :
		// ${a[-5]:=x}`, `${a[-5]=x}` and `${a[-5]:?m}` each write `a:
		// subscript out of range` once and stop, where this wrote that line
		// and then the store's refusal or the `?`'s sentence (#7548). bash
		// 5.3.20's read only reports and goes on, so it is not stopped here
		// and writes its two lines as before.
		return nil, true
	}
	if listed {
		return r.listedElementFields(s, sp, head, e, elems)
	}
	return r.positionalAtFields(s, sp, head, e)
}

// listedElementFields is Runner.expandAtList's answer for an expansion
// listBase took as a list: elems are its elements, and every operator on a
// list — the slice, the zip, the filters, the per-element operators, the
// join — is applied to them here.
func (r *Runner) listedElementFields(
	s syntax.Span,
	sp splitPolicy,
	head bool,
	e *syntax.ParamExpr,
	elems []string,
) ([]string, bool) {
	// A whole list has a value to work on where it has any element. See
	// Runner.payOutwardValueOperator.
	r.payOutwardValueOperator(e, "", len(elems) > 0)
	// `set -u` refuses a subscript that named no element, and this is
	// the path a plain `${a[9]}` takes — the scalar path's own check
	// never sees one. See checkNounsetElement (#2911), and
	// checkNounsetWholeArray for the list-shaped subscript it skips
	// (#2980).
	r.checkNounsetElement(e, elems)
	r.checkNounsetWholeArray(e)
	if len(elems) == 0 && e.Op == syntax.ParamNone && !e.Length && !e.Indirect &&
		r.rcExpandOn(s) && r.subscriptNamesOneValue(e) {
		// A lookup that names one value and found none is the empty
		// string rather than an empty list, so a distributing word keeps
		// the text around it — and like any empty unquoted value it is
		// no field on its own. Measured 2026-10-02 on zsh 5.9.2 with
		// `setopt rcexpandparam`, `a=(p q)` and `typeset -A h; h=(X x)`:
		//
		//	n=$a[5]  v=$a[(r)Y]  k=$h[(i)y]  m=$h[zz]   n= v= k= m=
		//	z=$a[(R)Y]  w=$h[(I)y]                      no word: a list
		//	print -l S $a[5] E                          S, E
		//
		// (#5151, a chunk of D04parameter.ztst).
		r.listNulls = []bool{true}
		return []string{""}, true
	}
	if e.Indirect && !dotRanged(e) {
		// A range has already answered with the subscripts it named.
		//
		// `${!a[@]}` is the array's *subscripts*, not its elements —
		// and the indirection was being ignored, so it answered with
		// the elements and a script iterating `for i in "${!a[@]}"`
		// silently looped over the wrong thing.
		//
		// The subscripts assigned, which is not `0..n-1`: an array
		// with a gap in it has subscripts the count never reaches.
		// Through a name reference like every other reading of the
		// name: `typeset -n r=v; v=(1 2)` answers `${!r[@]}` with the
		// subscripts of `v`. See interp/nameref.go.
		//
		// A chain that reaches into a nested element lists *that*
		// array's subscripts, not the name's. See
		// Runner.nestedChainSubscripts (#7366).
		if len(e.Leading) > 0 && r.sem().ChainedSubscriptReadsANestedValue == Yes {
			elems = r.nestedChainSubscripts(e)
		} else {
			elems = r.subscriptsOf(r.throughNamerefName(e.Name), len(elems))
		}
	}
	if e.Op == syntax.ParamSubstring && !dotRanged(e) {
		// A range has sliced itself: its offset is not counted from the
		// range's first element. See dotRangeSubscript.
		var stop bool
		if elems, stop = r.sliceListedElems(s, e, elems); stop {
			return nil, true
		}
	}
	if zipsElements(e.Op) {
		// Its own branch beside the four below rather than one of them:
		// those choose which elements survive and this produces a list
		// longer than either input, so reshapeScalar's string answer has
		// nowhere to put the second field. Quoted, the left operand is
		// one word before the zip sees it — which is why `"${a:^b}"` on
		// `(1 2 3)` and `(x y z)` is the two fields `1 2 3` and `x`, and
		// why that falls out of the rule rather than needing one.
		if s.Quoting != syntax.Unquoted {
			elems = []string{strings.Join(elems, r.ifsFirst(r.ifs()))}
			elems = r.zipElements(e, elems)
			if len(elems) == 0 {
				// The same guarantee the element filter below
				// records, and the only probe that can see it is a
				// field *count*: `a=(1 2 3); b=(); "${a:^b}"` is one
				// empty field where the unquoted spelling is none.
				// `printf '[%s]'` prints `[]` for no arguments at
				// all, so it answers both the same and reported this
				// as already correct.
				elems = []string{""}
			}
		} else {
			elems = r.zipElements(e, elems)
		}
	}
	if reshapesElements(e.Op) {
		// Which elements there are, rather than what each one
		// becomes — so this is here beside the slice and not with
		// the elementOp mapping further down, whose whole shape is
		// one output per input.
		//
		// Quoting decides what the operator is even looking at, and
		// this distributed regardless. The rule, measured: quotes
		// join first and `[*]` joins last. A quoted `"${a[*]:#p}"`
		// hands the operator the *joined string* and tests that one
		// value, so on `(foo bar baz)` with `ba*` nothing is dropped
		// and the whole array comes back — where filtering leaves
		// `foo`. That was the silent direction: a filter that ran
		// where the shell would have left the array alone, with no
		// diagnostic and status 0.
		//
		// A dropped value is one *empty* field rather than no field,
		// which is what quoting guarantees and what selectScalar
		// returning "" gives: `"${a[*]:*nope}"` is `n=1` in the shell
		// that has the operator, against `n=0` for the unquoted
		// spelling and for `[@]`.
		if s.Quoting != syntax.Unquoted && r.subscriptJoinsElements(e) {
			elems = []string{r.reshapeScalar(e, strings.Join(elems, r.ifsFirst(r.ifs())))}
		} else {
			elems = r.reshapeElements(e, elems)
		}
	}
	if e.Op == syntax.ParamTransform {
		// `"${a[@]@Q}"` is one transformed word per element — the
		// transformation distributes, measured, and the `[*]` join
		// below then applies to what came out rather than to what
		// went in.
		elems = r.transformElems(e, elems)
	}
	ifs, set := r.ifs()
	if elementOp(e.Op) {
		apply := r.elementOpApplier(e)
		mapped := make([]string, len(elems))
		for i, el := range elems {
			mapped[i] = apply(el)
		}
		if r.subscriptJoinsElements(e) && s.Quoting != syntax.Unquoted {
			// `"${a[*]#p}"` splits the panel: two shells trim each
			// element and join what is left, the third joins first
			// and trims the joined string once. Asked only when the
			// two readings actually differ — `${a[*]%b}` on `(aa ab)`
			// is `aa a` either way, and needs no answer.
			//
			// And asked only when it is *quoted*, which is the other
			// half of the same rule. The axis is a question about the
			// quoted form; the unquoted one has an answer nobody has
			// to be asked for — `a=(oxo yo); printf "[%s]" ${a[*]%o}`
			// is `[ox][y]` in bash, bash 3.2, ksh93 and zsh alike, so
			// the operator distributes and the elements go on to the
			// join below. Asking here gave the unquoted spelling the
			// quoted reading, and in the one dialect that answers no
			// it came back as a single field holding `oxo y`: the trim
			// silently applied to a boundary instead of to an element.
			//
			// *Which* subscripts join in quotes is
			// subscriptJoinsElements' question, and the branch above
			// already asks it that way. This spelled out `[*]` and a
			// search instead, which is that predicate with its range
			// clause struck off, so a quoted range trimmed each element
			// where the shell trims the joined string once: measured on
			// `a=(xa xb xc)`, `"${a[1,3]#x}"` and `"${a[1,3]/x/Y}"` are
			// `a xb xc` and `Ya xb xc` there, exactly what `[*]` gives,
			// against `a b c` and `Ya Yb Yc` from the reading that
			// distributed. The axis is only ever reached in the one
			// grammar that reads a comma as a range, which is the same
			// grammar `[*]` already asks it in.
			sep := r.ifsFirst(ifs, set)
			perElement := strings.Join(mapped, sep)
			joinedFirst := apply(strings.Join(elems, sep))
			if perElement == joinedFirst ||
				r.ask(r.sem().OperatorDistributesOverStarSubscript,
					"an operator on `${a[*]}` applying to each element") {
				elems = []string{perElement}
			} else {
				elems = []string{joinedFirst}
			}
		} else if joined, ok := r.joinsTheListBeforeAnOperator(e, elems, mapped, apply); ok {
			elems = joined
		} else {
			elems = mapped
		}
	}
	if r.subscriptJoinsElements(e) {
		// `[*]` is *one* field with the elements joined, where `[@]`
		// is one field each — the same difference `"$*"` has from
		// `"$@"`, and the reason both spellings exist. Taking the
		// `[@]` path for it produced no field at all inside a larger
		// word, so `echo "[${a[*]}]"` printed `[]`.
		//
		// A range joins on the same side of that line as the *name*
		// it was written on: measured, `"${a[1,2]}"` is one field
		// holding `x-y` under `IFS=-` exactly as `"$a"` is, and
		// `"${*[1,2]}"` is one field too — while `"${@[1,2]}"` is
		// one field per parameter, because `@` keeps its fields
		// however it is subscripted.
		if s.Quoting != syntax.Unquoted {
			return []string{r.globEscape(strings.Join(elems, r.ifsFirst(ifs, set)))}, true
		}
		// Unquoted, the join is a dialect's answer rather than the
		// spelling's, and it is the same answer `[@]` asks — measured,
		// an unquoted `[*]` and an unquoted `[@]` are the same fields
		// in every shell in the panel. So this hands the elements to
		// the list path instead of joining them here: bash and zsh
		// join them there and ksh93 and dash do not.
		//
		// The join here was unconditional, which is bash's answer
		// given to all four. `a=("x y" z); printf "[%s]" ${a[*]}` is
		// `[x y][z]` in zsh, which no arrangement of the *join* alone
		// reaches — but that row is measured with `shwordsplit` off,
		// where nothing is split at all, and with the option on the
		// same line is `[x][y][z]`. So it says the splitting answer
		// stands in front of the join, which is what elementFields
		// does, and nothing about the join itself (#4586).
		//
		// It also picks up the two stages `[@]` already asks about:
		// this path never glob-escaped, so `a=("zz*" other)` matched
		// the directory in the zsh dialect, where the shell leaves the
		// star alone.
		return r.tildeFlagElements(s, head, r.listElementFields(e, s, sp, elems)), true
	}
	if s.Quoting != syntax.Unquoted {
		if len(elems) == 0 && e.Op == syntax.ParamNone {
			if r.subscriptBeforeTheFirst && !r.subscriptIsARange(e) && r.flagKeepsFields(e) {
				// The one element named is the one before the first,
				// which in a quoted expansion that keeps its fields is no
				// field at all. Measured on zsh 5.9.2 under -f with one
				// parameter: `"${@[0]}"` and `"${@[(R)zz]}"` are no word,
				// where `"${@[5]}"`, past the other end, is one empty one
				// (#5992).
				return nil, true
			}
			if !r.wholeArrayIndex(e) && !dotRanged(e) && !r.subscriptIsARange(e) {
				// A subscript naming *one* element is one field
				// whatever the element turned out to be, exactly as
				// `"$unset"` is one empty field. Quoting is the whole
				// guarantee, and it does not depend on the element
				// being there.
				//
				// This asked the empty-array axis instead, so a gap
				// produced no field at all and every argument after
				// it moved up one — `set -- "${a[0]}" "${a[1]}"
				// "${a[5]}"` on a sparse array gave `$#` of 2, and a
				// script reading `$3` afterwards read what it thought
				// was `$4`. Two different questions: how many fields
				// an *empty list* makes, and how many a quoted
				// expansion of *one* element makes. Only the first is
				// a dialect's.
				//
				// A range is a list, and an empty one is no field —
				// which is what reaches here from `@`, the one name
				// whose range keeps its fields in quotes. Measured on
				// zsh 5.9.2 with one parameter, `"${@[2,-1]}"` is no
				// word, exactly as `"${(@)argv[2,-1]}"` is; the cells
				// where a range *does* make one empty word, `[2,3]`
				// there, arrive with that word already in elems
				// (#5955).
				return []string{""}, true
			}
			if r.subscriptNameIsAbsent(e) &&
				r.ask(r.sem().UnsetNameAtIsOneEmptyField,
					`a quoted "${a[@]}" on a name that holds nothing`) {
				// One dialect reads a name that is not a declared
				// array as a scalar, so a quoted whole-array
				// subscript on one nothing ever gave a value to is
				// the empty field `"$a"` would give.
				//
				// Guarded by the name being absent, which is the
				// only half that splits the panel. An array that
				// *exists* and has no elements is no field in every
				// column measured, so it falls through to the empty
				// slice below and asks nobody. The axis was asked
				// without that guard, which gave a declared empty
				// array the unset answer — and, in the dialect that
				// said yes, gave a spurious empty argument to every
				// `f "${a[@]}"` and `set -- "${a[@]}"` written
				// before anything filled the array, at status 0.
				return []string{""}, true
			}
		}
		return r.escapeAll(elems), true
	}
	return r.tildeFlagElements(s, head, r.listElementFields(e, s, sp, elems)), true
}

// sliceListedElems is the `${a[@]:offset:length}` of
// Runner.listedElementFields: elems sliced, or each one modified where the
// segment is a modifier list. stop reports that the expansion ends here with
// no fields.
func (r *Runner) sliceListedElems(s syntax.Span, e *syntax.ParamExpr, elems []string) (sliced []string, stop bool) {
	if (e.Name == "@" || e.Name == "*") &&
		!r.ask(r.sem().SubstringOfPositionalsSlicesTheList, "`${@:offset}` being a slice of the positional list") {
		if r.unspecified {
			return nil, true
		}
		return r.substringOfTheJoinedList(e, elems, s.Quoting != syntax.Unquoted), false
	}
	if kept, refused, handled := r.quotedJoinDropsModifiers(
		elems, e, s.Quoting != syntax.Unquoted,
	); handled {
		// The quotes join what the slice leaves, and the modifiers
		// after it change nothing. See
		// Runner.joinedSliceDropsModifiers (#7889).
		if refused {
			return nil, false
		}
		return kept, false
	}
	if out, isMods := r.modifiedElements(
		modifierSubjects(elems, e, s.Quoting != syntax.Unquoted, r), e,
	); isMods {
		// A range whose segment is a modifier list applies to each
		// element rather than slicing the list — see
		// Runner.modifiedElements for the measurement.
		return out, false
	}
	if r.emptyArraySliceReadsNothing(e, elems) {
		// Nothing to slice and nothing read to slice it with. See
		// Runner.emptyArraySliceReadsNothing.
		return nil, false
	}
	elems = r.positionalSliceElems(e, elems)
	// The offset counts the subscripts of the cell the elements
	// came from, which for a reference resolving outward is the
	// shell's own (#7955).
	putBack := r.liftWhereOutward(e.Name)
	off := r.tableSliceOffset(e, r.numOf(e.Arg, e, e.Arg2), len(elems))
	elems = sliceElems(elems, r.sparseSliceOffset(e, elems, off), e, r)
	putBack()
	return elems, false
}

// positionalAtFields is Runner.expandAtList's answer for what listBase did
// not take as a list: the positional parameters, `$@` and `$*`, bare or
// under a transformation. ok is false for every other expansion, which the
// scalar path answers.
func (r *Runner) positionalAtFields(s syntax.Span, sp splitPolicy, head bool, e *syntax.ParamExpr) ([]string, bool) {
	// `${@@Q}` and `${*@Q}`: a transformation distributes over the positional
	// parameters exactly as it does over a whole array — one word per
	// parameter for `@`, joined for `*`. Measured with zero parameters too:
	// zero fields, the same answer `"$@"` gives.
	if (e.Name == "@" || e.Name == "*") && e.Op == syntax.ParamTransform &&
		e.Index == nil && !e.Length && !e.Indirect {
		elems := r.transformElems(e, r.params())
		// Quoted, the two spellings are the whole of the difference: `*`
		// joins on the first character of IFS and `@` keeps its fields.
		if s.Quoting != syntax.Unquoted {
			if e.Name == "*" {
				ifs, set := r.ifs()
				return []string{r.globEscape(strings.Join(elems, r.ifsFirst(ifs, set)))}, true
			}
			return r.escapeAll(elems), true
		}
		// Unquoted, both spellings go the way every other unquoted list
		// expansion goes. This branch used to join `*` and split what came
		// out, which is the reading elementFields already holds — and holds
		// *conditionally*, because the join is only a different answer where
		// the split then runs on what it produced. With `IFS=` set and empty
		// there is no split to undo it, so joining gave one field where the
		// panel gives one per parameter: `set -- ' a ' ' b '; IFS=;
		// printf '<%s>' ${*@Q}` is `<' a '><' b '>` in bash 5.3.20, 5.3.15
		// and ksh93, and was `<' a '' b '>` here. Every other operator on
		// `*` — `${*,,}`, `${*##}`, `${*:1:2}` — already came through here
		// and was right, and so was a bare `$*`, which is the same defect
		// this branch was left holding after the scalar path was fixed
		// below.
		return r.tildeFlagElements(s, head, r.elementFields(elems, sp, r.globSubstAnswer(s))), true
	}
	if e.Op != syntax.ParamNone || e.Length {
		return nil, false
	}
	if e.Name == "*" {
		// A bare `$*` unquoted is the same question the subscripted spelling
		// asks, reached by its own branch: it was joining unconditionally too,
		// on the scalar path, so `IFS=:; set -- x y; printf "[%s]" $*` was one
		// field `x:y` in the zsh dialect where the shell gives two.
		//
		// Only unquoted. `"$*"` is one field holding the join in every shell
		// measured, and it stays on the scalar path that produces it — the
		// same division the subscripted spelling keeps above.
		if s.Quoting != syntax.Unquoted {
			return nil, false
		}
		return r.tildeFlagElements(s, head, r.elementFields(r.params(), sp, r.globSubstAnswer(s))), true
	}
	if e.Name != "@" {
		return nil, false
	}
	if s.Quoting != syntax.Unquoted {
		// Escaped for the same reason every other quoted expansion is: the
		// fields go on to pathname expansion, and a `*` in a *value* is not
		// a pattern. Returning them raw made `set -- "$x"` glob.
		return r.escapeAll(r.params()), true
	}
	// Unquoted, each parameter goes through the same two stages every other
	// expansion does.
	return r.tildeFlagElements(s, head, r.elementFields(r.params(), sp, r.globSubstAnswer(s))), true
}

// listElementFields is elementFields for the list path, which knows what the
// elements came from: the empty fields an `=` split a level down made are
// bare, and kept unquoted as they are in a flag group (#5299). With `IFS=:`
// and `u=a::b:`, `${${=u}}` is the four words `a`, nothing, `b`, nothing in
// zsh 5.9.2, where an array's empty element is gone unquoted (#5312).
func (r *Runner) listElementFields(e *syntax.ParamExpr, s syntax.Span, sp splitPolicy, elems []string) []string {
	fields := r.elementFields(elems, sp, r.globSubstAnswer(s))
	if e.Inner != nil && e.Op == syntax.ParamNone && r.nestedElementsAreBare(e) == nestedBareFromAnIFSSplit {
		r.listNulls = nil
	}
	return fields
}

// elementFields is what an unquoted list expansion yields: the fields its
// elements become, one element at a time.
//
// The two stages that follow an expansion are the dialect's — whether the
// result is split on IFS, and whether what comes out is read as a pattern —
// and this path was performing both without asking either. Every element went
// through splitFields unconditionally and none was ever glob-escaped, so an
// element holding a separator became two arguments and one holding a `*`
// became whatever the directory happened to contain, at status 0 both times.
// `$@`, `${a[@]}` and — since a bare array name is the elements — `$a` all
// arrive here, which is why `for f in $files` was wrong for any filename with
// a space in it.
//
// Asked per element and only where the answer could change the result, which
// is the same discipline expansionResult follows for the scalar path: a
// element with no separator in it is not split either way, and one with no
// metacharacter is not a pattern either way.
func (r *Runner) elementFields(elems []string, sp splitPolicy, glob Answer) []string {
	perElement, marks := r.splitEachElement(elems, sp, glob)
	r.listNulls, r.listEdges = marks.nulls, marks.edges
	// The third reading of the same word, and it is asked in front of the
	// join because it is about the same gap: the boundary the join replaces
	// with a written separator is the boundary this one makes a delimiter.
	// A dialect answering yes here has no join left to make — its elements
	// went into one string already — so the two are alternatives rather than
	// stages. See interp/listboundary.go.
	if across, acrossMarks, ok := r.listBoundaryFields(elems, perElement, marks, sp, glob); ok {
		r.listNulls, r.listEdges = acrossMarks.nulls, acrossMarks.edges
		return across
	}
	if !r.listCouldJoinDifferently(elems) {
		return perElement
	}
	// The join is only ever a *different* reading where the split then runs
	// on what it produced. With splitting off there is nothing to undo it and
	// the whole list would come back as one field, which no shell in the
	// panel does — zsh has its splitting off by default and still gives one
	// field per element. So the splitting answer stands in front of this one,
	// and where it says no the question is never reached.
	if !r.ask(sp.answer(r.sem().SplitParamExpansion),
		"splitting an unquoted parameter expansion") {
		return perElement
	}
	ifs, set := r.ifs()
	// One element and never an empty one: listCouldJoinDifferently has
	// already refused an IFS with no first character, and a join of two or
	// more elements on a separator that is something is something. So the
	// joined reading has no marks of its own, and the comparison below is
	// between the two readings exactly as they stood before the marks
	// existed — which is what keeps adding them from moving any dialect's
	// answer to UnquotedListJoinsOnIFS.
	joined, joinedMarks := r.splitEachElement([]string{strings.Join(elems, r.ifsFirst(ifs, set))}, sp, glob)
	if slices.Equal(withoutNullFields(perElement, marks.nulls), joined) {
		// The two readings coincide, which is the common case: under a
		// whitespace IFS a run of separators is one delimiter and an empty
		// element leaves nothing behind either way. Asking here would make
		// every `for f in $@` demand a dialect for a question that has only
		// one answer — see the note on UnquotedListJoinsOnIFS.
		return perElement
	}
	if r.ask(r.sem().UnquotedListJoinsOnIFS,
		"an unquoted list joining its elements before it is split") {
		// The join destroyed the elements, so there is nothing left that is
		// an empty *element* — what the split made of the joined string is
		// an ordinary field, and `IFS=:; set -- '' c` is `[][c]` in the
		// two columns that join — bash, and zsh once its splitting is on —
		// against `[c]` in ksh93 and dash, which do not.
		//
		// The edges are the joined string's, though, and not nothing: the
		// split still ran, and `IFS=:; set -- 'b:' ''; x$@y` is
		// `[xb] [] [y]` in bash 5.3.20, where the separator the join wrote
		// at the end is the boundary the `y` stands behind.
		r.listNulls, r.listEdges = nil, joinedMarks.edges
		return joined
	}
	return perElement
}

// unsplitJoinSeparator is the character a list expansion is joined with when
// it reaches a context that keeps no fields — an assignment's value, a `case`
// subject, a `[[ ]]` operand, a here-document body, a redirection's target.
//
// It exists because those callers were joining on a hard space, chosen before
// there was a rule. Silent in the shape that is hardest to see: the default
// IFS begins with a space, so every script that leaves IFS alone got the right
// answer and the one that sets it got a wrong one at status 0.
//
// Two spellings and two different questions:
//
//   - `*` — `$*`, `${a[*]}`, and a range subscript, which joins on the same
//     side of that line as the name it was written on. The first character of
//     IFS in every graded dialect's shell, so no answer is needed. bash 3.2
//     joins an unquoted `${a[*]}` on a space instead, which is the one
//     deviation in the panel and is recorded rather than modeled: it is a
//     version this repository grades nothing against, and the same build
//     joins `$*` on IFS, so the shell disagrees with itself.
//   - `@` — `$@` and `${a[@]}`, which is UnsplitAtListJoinsOnIFS. bash and
//     ksh93 rejoin on a space where zsh and dash use IFS.
//
// The separator is decided from the *node* rather than from the fields,
// because the two spellings produce identical fields and differ only in what
// the caller is entitled to do with them. That is also why the join lives at
// the callers and not inside expandAt: expandAt returns fields on purpose,
// and it is the caller that has decided not to keep them.
//
// Asked only where the two readings differ, which for this question is not
// the guard listCouldJoinDifferently uses. The join happens either way here
// and only its character is in doubt, so an IFS that is set and *empty* is a
// live answer rather than a reason to stay quiet — joining with nothing is
// what zsh does, and `IFS=""; a=(x y); v=$a` is `xy` there against `x y` in
// bash. What does make the readings coincide is a first character that is
// already a space, and a list too short to use a separator at all.
func (r *Runner) unsplitJoinSeparator(star bool, n int) string {
	sep := r.ifsFirst(r.ifs())
	if n < 2 || sep == " " {
		// No separator is used, or IFS already begins with the space the
		// other reading would have supplied. Either way there is nothing to
		// ask about, and asking would make every `v=${a[@]}` under the
		// default IFS demand a dialect.
		return " "
	}
	if star {
		return sep
	}
	if r.ask(r.sem().UnsplitAtListJoinsOnIFS,
		"an unquoted `@` list joining on IFS where nothing is split") {
		return sep
	}
	return " "
}

// starSpelled reports whether a node is the `*` half of the pair — the half
// whose separator needs no dialect.
//
// A range subscript joins on the same side of the line as the *name* it was
// written on, which is the rule subscriptJoinsElements already carries for the
// quoted spelling. Asking it here rather than restating it is what keeps the
// two from drifting.
func (r *Runner) starSpelled(e *syntax.ParamExpr) bool {
	return e != nil && (e.Name == "*" || r.subscriptJoinsElements(e))
}

// joinUnsplit is unsplitJoinSeparator applied, for the callers that hold both
// the node and the fields.
func (r *Runner) joinUnsplit(e *syntax.ParamExpr, parts []string) string {
	return strings.Join(parts, r.unsplitJoinSeparator(r.starSpelled(e), len(parts)))
}

// joinUnsplitEscaped is joinUnsplit for the callers whose parts are in the
// **escaped form** rather than raw values.
//
// It differs in one character and that character is a backslash. The escaped
// form spells "this was quoted" as a backslash in front of a character, so a
// separator dropped between two parts straight off IFS is read as a mark and
// removed with the marks: measured 2026-09-22 against bash 5.3.20, zsh 5.9.2,
// ksh93u+ and dash, `IFS='\'; set -- x y; v=$*` assigns `x\y` everywhere,
// where this shell assigned `xy` at status 0 — the separator vanished, and
// nothing said so. A separator is a character of IFS's own *value*, so the
// escaping a value gets is the escaping it needs.
//
// Not globEscape, which would mark the metacharacters too: an IFS
// metacharacter that reaches a pattern operand stays live, measured on the
// same build — with `IFS='*'` and parameters `x` and `y`, `${v%$*}` trims
// `Zxay` to `Z`, so the star the join supplied matched a character the
// subject had rather than one it spelled.
//
// The raw spelling above is still what [Runner.readParamSource] and
// [Runner.bracedWholeArrayReference] want: those join *values*, and a value's
// backslash is already a backslash there.
func (r *Runner) joinUnsplitEscaped(e *syntax.ParamExpr, parts []string) string {
	sep := r.unsplitJoinSeparator(r.starSpelled(e), len(parts))
	return strings.Join(parts, escapeValueBackslashes(sep))
}

// bracedWholeArrayReference is the scalar reading of `${r}` where `r` is a
// reference aimed at the whole of an array — the half of the spelling split
// Runner.namerefSplicesItsArray holds the other half of.
//
// Two things it decides and the splice does not, both measured 2026-09-19 on
// bash 5.3.20 with `env -i PATH=/usr/bin:/bin LC_ALL=C`, under `-c`, a script
// file and standard input alike:
//
//	IFS=-; a=(aa bb); "${r}"       aa-bb, where "${a[@]}" joins with a space
//	a=(); set -u; "${r}"           r: unbound variable, where "$r" is silent
//	a=(""); set -u; "${r}"         the empty element, silently
//	a=(); "${r-D}"                 D
//	a=(""); "${r+S}"               S
//
// So the join is the one `*` makes — the first character of `IFS` — and a
// list with **no elements** reads as unset through the reference, where one
// holding a single empty element reads as set. Neither follows from the
// direct spelling: `${a[*]}` on an array assigned `()` is silent under
// `set -u` in the same run, so this is a fact about reading a list through a
// reference rather than about the subscript.
//
// **The separator is the target's own, and one row of it is measured and not
// matched.** Through joinUnsplit, so a `a[*]` target joins on `IFS` and a
// `a[@]` target rejoins on a space, exactly as the written spellings do. That
// is right wherever the reference is read into an assignment and wrong for a
// `a[@]` target read as a *word* under a non-default `IFS`: measured the same
// day, `IFS=-; a=(aa bb)` with `typeset -n r=a[@]` is
//
//	v="${r}"                aa bb     the space, as `v="${a[@]}"` is
//	printf '<%s>' "${r}"    <aa-bb>   IFS, as `"${a[*]}"` is
//
// so that shell's join is **context-dependent** and the two contexts read the
// reference as two different targets. Nothing in this engine's scalar read
// knows which context it is in, and the row is unchanged by this function
// either way — it answers the space in both contexts here, as it did before
// any of this. Written down rather than left to be rediscovered, because a
// join that is right under the default `IFS` is the shape that hides.
func (r *Runner) bracedWholeArrayReference(e, aimed *syntax.ParamExpr) (string, bool, bool) {
	if e.Bare || e.Length {
		return "", false, false
	}
	elems, ok := r.arraySubscript(aimed)
	if !ok {
		return "", false, false
	}
	return r.joinUnsplit(aimed, elems), len(elems) > 0, true
}

// listCouldJoinDifferently is whether joining the elements could reach a
// different set of fields from taking them one at a time.
//
// It cannot when there is nothing to join — one element is its own join — and
// it cannot when there is nothing to join *with*: an IFS that is set and empty
// has no first character, and no shell in the panel joins there, so
// `IFS=""; set -- x y` is two fields for `$@` and for `$*` alike.
//
// Past those, the join changes nothing unless some element is empty or carries
// a separator of its own. Joining n elements that hold no separator puts one
// between each pair and splitting takes them straight back out, so the answer
// is the elements either way — which is what keeps a plain `for f in $@` from
// demanding a dialect.
func (r *Runner) listCouldJoinDifferently(elems []string) bool {
	ifs, set := r.ifs()
	if len(elems) < 2 || r.ifsFirst(ifs, set) == "" {
		return false
	}
	for _, el := range elems {
		if el == "" || containsAnyOf(el, ifs) {
			return true
		}
	}
	return false
}

// splitEachElement is the reading that takes the elements one at a time.
//
// The other reading joins them first, and elementFields above is what chooses
// between the two.
func (r *Runner) splitEachElement(elems []string, sp splitPolicy, glob Answer) ([]string, listMarks) {
	ifs, set := r.ifs()
	split := sp.answer(r.sem().SplitParamExpansion)
	var out []string
	var marks listMarks
	if len(elems) > 0 {
		// At least a field per element, so room for that up front (#6362).
		// Not for an empty list, whose answer is nil rather than empty.
		out = make([]string, 0, len(elems))
		marks.nulls = make([]bool, 0, len(elems))
	}
	keep := func(fields ...string) {
		out = append(out, fields...)
		for range fields {
			marks.nulls = append(marks.nulls, false)
		}
	}
	for i, el := range elems {
		if el == "" && (r.expandingNestedInner || sp == splitNever) {
			// Unless the fields are an inner's, where the element is a value
			// the operator around it is about to read rather than a word the
			// command line is about to lose. See Runner.expandingNestedInner.
			//
			// Or unless nothing is going to keep the fields at all. In a
			// context that keeps one word the caller joins what comes back,
			// so an element dropped here is a *separator* dropped rather
			// than a field — and the empty element is exactly the shape
			// whose whole contribution is the separator beside it. Measured
			// 2026-09-12, `set -- a "" b; x=$@`, which is portable enough
			// to ask every column: dash, bash 5.3, ksh93 and zsh all answer
			// `a  b`, and `set -- "" ""; x=$@` is one space in all four.
			// The `*` spelling answers the same in every column including
			// bash 3.2. This dropped the element and answered `a b`.
			//
			// bash 3.2 is the one deviation, and only on `@`: it answers
			// `a b` and an empty string. Recorded rather than modeled, for
			// the reason unsplitJoinSeparator gives about the very same
			// pair of spellings — it is a version this repository grades
			// nothing against, and the same build answers `a  b` to `$*`,
			// so the shell disagrees with itself (#2326).
			keep(r.escapeResult(el, glob))
			continue
		}
		if el == "" {
			// An unquoted empty element is no *value* — which
			// under a whitespace IFS is unanimous and has nothing to do with
			// splitting: zsh drops it with its splitting turned off exactly
			// as bash drops it with splitting on.
			//
			// Under a non-whitespace IFS it is not unanimous, and the
			// disagreement is not about the element at all — it is about
			// whether the list was joined before it got here. bash and zsh
			// join, so the empty element is a separator meeting a separator
			// and the field between them survives; ksh93 and dash do not
			// join, and here it is. UnquotedListJoinsOnIFS is that
			// question, and elementFields asks it.
			//
			// It is still a **field**, though, and the field is what the
			// word is built from: the removal belongs to the word and not
			// to the element, because what decides it is the text written
			// beside the expansion. Marked here and spent there. See
			// interp/emptynullfield.go.
			out = append(out, "")
			// A null the word removes, unless this is the last element of a
			// list with something in front of it and the dialect keeps the
			// field such an element leaves. See
			// interp/trailingelementfield.go.
			marks.nulls = append(marks.nulls, !r.trailingElementLeavesAField(elems, i))
			continue
		}
		doSplit := false
		if containsAnyOf(el, ifs) {
			doSplit = r.ask(split, "splitting an unquoted parameter expansion")
		}
		// Before the split rather than after, as the scalar path does it:
		// what the escape adds is backslashes, which no IFS puts a field
		// boundary on.
		el = r.escapeResult(el, glob)
		if doSplit {
			// The two edges of the split, kept for the *list* rather than
			// for the element: only the first element's opening one and the
			// last element's closing one have anything to separate, since
			// an element in the middle is already a field away from its
			// neighbors. This is the pair the scalar path reads, read here
			// — see interp/splitawayedge.go.
			if i == 0 {
				marks.edges.lead = leadingSeparatorEdge(el, nil, ifs, set)
			}
			fields, openEnd := r.splitFieldsAskEdge(el, nil, ifs, set)
			if i == len(elems)-1 {
				marks.edges.openEnd = openEnd
			}
			if len(fields) == 0 && r.trailingElementLeavesAField(elems, i) {
				// An element that split away to nothing, in the position
				// and the dialect where the boundary it left is a field of
				// its own rather than an open end. See
				// interp/trailingelementfield.go.
				marks.edges.openEnd = false
				keep("")
				continue
			}
			// Whatever the splitter makes of a non-empty element is an
			// ordinary field, empty ones included: `IFS=:; set -- ':b' c`
			// is `[][b][c]` in bash, ksh93 and dash, so the null a leading
			// separator writes is kept where the null an empty element
			// makes is not.
			keep(fields...)
			continue
		}
		keep(el)
	}
	return out, marks
}

// splitPolicy says what the context a span is expanded in does with a result
// that could split into fields.
//
// An ordinary word asks the dialect's axis. The contexts that never split —
// an assignment's value, `[[ ]]` operands, a case subject, a here-document
// body — must not ask it, because the exemption there is unanimous across the
// panel and an unanswered axis refuses only where the shells genuinely
// disagree; asking anyway made the bare core refuse `x=$two` on a question no
// shell answers differently. The redirection target's ordinary-word view
// splits without asking, because whether that view applies at all is the
// redirection's own axis, asked where the two readings differ.
type splitPolicy uint8

const (
	splitByDialect splitPolicy = iota // an ordinary word: the axis decides
	splitNever                        // a unanimously exempt context
	splitAlways                       // the ordinary-word view of a redirection target
)

// answer resolves the policy against the dialect's own answer. A context that
// never splits, or always does, needs nothing from anyone — which is what
// keeps the refusal for the axis at genuine disagreements only.
func (sp splitPolicy) answer(a Answer) Answer {
	switch sp {
	case splitNever:
		return No
	case splitAlways:
		return Yes
	}
	return a
}

// expandSpan expands one span, reporting whether its result is subject to
// field splitting. Only unquoted expansions are; literal text never is,
// however it was written.
// head says nothing has been accumulated in front of this span in the word
// being built, which is what the `${~spec}` flag's tilde half asks about: a
// substituted tilde expands where a written one would, and a written one
// expands only at the head of a word.
func (r *Runner) expandSpan(s syntax.Span, sp splitPolicy, head bool) (text string, split bool) {
	// The same arming expandAt makes, for the words that reach the scalar
	// path without going through it: `${a[$(f)]-D}` asks whether its test
	// fires, what the array came to and what the value behind both is, and
	// those are readers of one expansion's brackets. See subscriptSubstHold
	// (#3240) — arming twice for one word is a no-op, so the list half
	// falling through to this one keeps the hold it opened.
	defer r.armSubscriptSubsts(s).undo()
	unquoted := s.Quoting == syntax.Unquoted
	switch s.Kind {
	case syntax.Literal:
		if s.Quoting == syntax.DollarSingleQuoted {
			// `$'a\tb'` is a tab, and the lexer kept both bytes on purpose so
			// the source text stays recoverable. Decoding it here is what was
			// missing: the quoting was recorded, nothing read it, and the
			// escape reached the output as the two characters it was written
			// as. The result is quoted text like any other.
			return r.globEscape(r.expandDollarSingle(s.Value)), false
		}
		// Literal text is never split, however it was written. Its
		// metacharacters stay live only when it was unquoted; quoting is
		// what decides whether text is a pattern at all.
		if unquoted {
			return s.Value, false
		}
		if r.tildeGlobClassWord && kshClassEscapeSpan(s) {
			// A backslash the script wrote in front of a class letter, in a
			// word that carries a `~(K)` group: the pair is the glob's own
			// and has to reach the matcher as it was written.
			//
			// **Written as a backslash and not as a mark**, which is the
			// decision #5012 is about. The obvious objection is that a
			// surviving backslash reaches the output of a field that matches
			// nothing — but globUnescape is what puts such a field back, and
			// it strips a backslash from in front of whatever follows it. So
			// the byte is a quoting mark on the way out as much as on the way
			// in, and `echo ~(K)a\db` in an empty directory prints
			// `~(K)adb` here and there alike. A mark of its own would buy a
			// second alphabet and the same answer.
			//
			// **Narrowing kshClassEscapeSpan to the letters the two
			// families name is an equivalent mutant on this surface**, and
			// it is written down so the next reader does not go looking for
			// the row that would kill it. A backslash in front of a letter
			// neither family names reads as that letter anyway — this
			// glob's escape set reaches every byte — and globUnescape
			// strips it from an unmatched field either way, so
			// `~(K)a\qb` names `aqb` with the check and without it. The
			// check is load-bearing for Runner.patternOf, which is the
			// other reader, and it is kept here for what it *says*.
			return "\\" + s.Value, false
		}
		return r.globEscape(s.Value), false
	case syntax.ParamExp:
		// An unbraced subscript the run does not read as one leaves the
		// parameter behind and hands the brackets back as text. See
		// baresubscript.go.
		pe, tail := r.unreadBareSubscript(r.indirectionReadAsTheSubscriptFlag(s))
		savedLive, savedHead, savedWritten := r.liveMarksFor, r.liveMarksAtHead, r.marksWrittenFor
		r.liveMarksFor, r.liveMarksAtHead, r.marksWrittenFor = pe.Param, head, nil
		v := r.expandParam(pe.Param)
		r.liveMarksFor, r.liveMarksAtHead, r.marksWrittenFor = savedLive, savedHead, savedWritten
		text, split := r.expansionResult(v, unquoted, r.globSubstAnswer(pe),
			splitFlagAnswer(pe, sp, r.sem().SplitParamExpansion),
			"splitting an unquoted parameter expansion")
		// Before the split, which is measured: `${~v}` on `~/zz ~/qq` is the
		// head expanded and the second tilde left alone, so the value's head
		// is what the flag reaches and not each field's.
		text = r.tildeFlagHead(pe, head, text)
		if tail != nil {
			t, tailSplit := r.bareSubscriptText(tail, sp)
			text += t
			split = split || tailSplit
		}
		return text, split
	case syntax.CommandSubst:
		v := r.commandSubst(r.ctx, s)
		text, split := r.expansionResult(v, unquoted, r.sem().GlobExpansionResults,
			sp.answer(r.sem().SplitCommandSubstitution), "splitting an unquoted command substitution")
		// A globbed result's head takes the filename expansion a written
		// word's does, where the dialect says so (#7774).
		return r.tildeFlagHead(s, head, text), split
	case syntax.ProcSubstIn, syntax.ProcSubstOut, syntax.ProcSubstFile:
		// A path, and a path is never split or globbed however it was
		// written: what came back is a name this shell just made, not text
		// from somewhere that might contain a separator.
		path, ok := r.takeMadeFirst(s)
		if !ok {
			return "", false
		}
		return r.globEscape(path), false
	case syntax.ArithSubst:
		// Through the subscript hold, which is what keeps `${a[$((i++))]}` to
		// one move of `i` however many readers the expansion has. See
		// subscriptSubstHold (#3240).
		v, ok := r.subscriptArith(r.expandingWord, s)
		if !ok {
			return "", false
		}
		split := sp.answer(r.sem().SplitParamExpansion)
		if unquoted && split != No {
			// The one column that never splits this result, asked only where
			// there is a separator to split at. See
			// Semantics.ArithExpansionIsSplit.
			if ifs, _ := r.ifs(); containsAnyOf(v, ifs) &&
				!r.ask(r.sem().ArithExpansionIsSplit, "splitting the result of an arithmetic expansion") {
				split = No
			}
		}
		return r.expansionResult(v, unquoted, r.sem().GlobExpansionResults,
			split, "splitting an unquoted arithmetic expansion")
	}
	return "", false
}

// arithSpanValue evaluates an arithmetic substitution and returns its text,
// reporting whether it produced one at all. A false means the expansion has
// already failed and said so, and the command must not run.
//
// It is a function of its own because a pattern operand needs the same value —
// `${v#$((1+1))}` strips a `2` in every shell in the panel — and the failures
// below have to be reported identically wherever the expression stands rather
// than once here and approximately somewhere else.
func (r *Runner) arithSpanValue(s syntax.Span) (string, bool) {
	// An empty expression is zero in three of the four and an error in
	// dash, which wants a primary and stops the script. Asked only when
	// the text really is empty.
	if strings.TrimSpace(s.Value) == "" &&
		r.ask(r.sem().EmptyArithExpressionIsAnError, "an empty arithmetic expression being an error") {
		// The expression is quoted back blanks and all: measured
		// 2026-10-04 on dash 0.5.12, `$(( ))` is `expecting primary: " "`
		// and `$((  ))` is the same with two.
		r.diagf("%s\n", Wording(r.diag().ArithEmptyExpression,
			`arithmetic expression: expecting primary: "%[1]s"`, s.Value))
		r.expandErr = true
		return "", false
	}
	if r.unspecified {
		r.expandErr = true
		return "", false
	}
	// The expression's text is re-lexed, so what it holds is at a level of
	// its own — and one with no sentence of its own, which is the whole of
	// what substLevel.arith says (#3355).
	defer r.inArithText(s).undo()
	failedBefore := r.expansionHasFailed()
	tree, text, perr := r.arithTreeOver(s.Arith, s.Value, arithTextWritten)
	if r.expansionFailedHere(failedBefore) {
		// The text would not expand, and has said so where it failed. What it
		// left is not the expression the script wrote, so it is neither read
		// nor evaluated: measured 2026-10-31 under `-c`, `readonly a; echo
		// $(( b=1${a[1]:=x}5 ))` is the refusal alone in bash 5.3.20, ksh93u+
		// and zsh 5.9.2, as `echo $(( b = $((1/0)) + 1 ))` is the division
		// alone, where this went on to read `b=1x5` or `b = + 1` and refuse
		// that too. The `(( ))` command makes the same stop (#7189).
		r.expandErr = true
		return "", false
	}
	if perr != nil {
		// A failure to *read* the expression, which can only happen once
		// it has been expanded — so it is reported here rather than by
		// the parser, exactly as the shells report it.
		r.sayArithSpanFailure(r.diag().ParseFailure(perr))
		r.expandErr = true
		return "", false
	}
	v, err := r.evalNum(tree)
	if err != nil {
		if !errors.Is(err, errReadonlyRefusedInACommand) {
			// The marker a store refused while a builtin runs stops the
			// evaluation with, which has written its own refusal: worded,
			// it came out as a second complaint, `r=5: readonly refusal
			// already reported`, behind bash 5.3.20's single `r: readonly
			// variable` for `read 'x[$((r=5))]'` (#7633).
			r.sayArithSpanFailure(r.arithFailure(text, err))
		}
		// The command must not run: `echo $((1/0))` fails in every shell
		// in the panel rather than echoing an empty string.
		r.expandErr = true
		return "", false
	}
	// An output format is at the top of the tree rather than anywhere the
	// evaluation could have left it behind, so the result is written from the
	// node: see interp/arithoutput.go.
	format, _ := tree.(*syntax.ArithOutput)
	return r.formatUnder(format, v), true
}

// expansionResult applies the two axes that govern what happens to the result
// of an expansion: whether it is field-split, and whether its metacharacters
// stay live for pathname expansion.
//
// Quoted, neither applies — that is universal. Unquoted, both are dialect
// questions, and zsh answers no to both while everything else answers yes.
func (r *Runner) expansionResult(v string, unquoted bool, glob, split Answer, axis string) (string, bool) {
	// A `:s` replacement's deferred expansions, which run now that every
	// modifier and flag has. See pendingMark.
	v = r.resolvePending(v)
	if !unquoted {
		return r.globEscape(v), false
	}
	// Both axes are asked only when the value could actually differ: a result
	// with no separator in it is not split either way, and one with no
	// metacharacter is not a pattern either way.
	doSplit := false
	// Asked against the *actual* separators, not a guess at them: with
	// IFS=: a value holding no space still splits, and hardcoding whitespace
	// here silently stopped it.
	//
	// And not read at all where the answer is already no — an assignment's
	// value, a `[[ ]]` operand — since asking No is false whatever IFS holds,
	// and the read is a full variable lookup on every such expansion (#6353).
	if split != No {
		if ifs, _ := r.ifs(); containsAnyOf(v, ifs) {
			doSplit = r.ask(split, axis)
		}
	}
	return r.escapeResult(v, glob), doSplit
}

// escapeResult puts one unquoted expansion result into the escaped form a
// field is carried in.
//
// One function rather than one per caller: the scalar path and the list path
// asked this same question with the same four dialect flags, and the second
// copy is what would have kept #1222 alive for `${a[@]}` after the first was
// fixed.
func (r *Runner) escapeResult(v string, glob Answer) string {
	if plainField(v) && !strings.ContainsAny(v, "[]") {
		// Nothing in it for any of the marks below to mark: no backslash, no
		// pattern character, no group syntax, no mark of ours. The brackets
		// are kept out although plainField admits them as written text: a
		// `]` a value supplies is marked so that it closes nothing the
		// source opened (`k="]"; echo nos[a$k` is a bad pattern in zsh), and
		// a lone `[` is the one a brace-stopped glob still marks. See
		// interp/plainword.go.
		return v
	}
	// The list path reaches here without passing expansionResult, so a
	// `:s` replacement's deferred expansions are run here too. See
	// pendingMark.
	v = r.resolvePending(v)
	if r.liveMarksRead(v) {
		// A `:s` replacement's pattern characters, which stay live in a
		// result that is otherwise text. See liveMark.
		return escapeWithLiveMarks(v)
	}
	// The value's own backslashes are marked whatever the answer below is:
	// they are not metacharacters, and no dialect disagrees about them.
	//
	// The question below is then asked of the marked form rather than of the
	// value, which reads consistently and is not a behavior choice — the two
	// are the same predicate. Marking turns each `\c` of the value into
	// `\\` plus `\c`, so the scan consumes exactly the characters it
	// consumed before and every other byte is unchanged and in order.
	// Checked by enumeration over four hundred thousand random strings on
	// the metacharacter alphabet, in all four flag combinations.
	esc := escapeValueBackslashes(v)
	// Asked of the reading that leaves the *most* live, because the mark a
	// value's backslash leaves has not chosen one yet and this question comes
	// first: a field the data reading would glob is one the dialect must be
	// asked about, even where two of the three readings would have left it
	// alone. Answering no here escapes the whole value and the mark never
	// reaches a field, which is what keeps the shell that globs no expansion
	// result from being asked the backslash question at all.
	if r.resultReadsAsPattern(r.rewriteValueBackslashes(esc, ValueBackslashIsData)) &&
		!r.ask(glob, "globbing the result of an expansion") {
		// zsh does not treat the result of an expansion as a pattern. The
		// same rule decides `[[ abc == $p ]]`, which is one behavior
		// observed twice rather than two quirks.
		return r.globEscape(v)
	}
	// Two marks over one value, and they are different questions about the
	// same result: which of its characters may build a pattern *group*, and
	// which of its leaves the written brace in front of it has taken the
	// match from. See markGroupSyntaxFromTheValue and
	// markPatternLeavesBehindABrace; each is a no-op where the value carries
	// nothing it reads.
	if glob == No {
		// Where the dialect globs no result at all, its group syntax is
		// text even when this dialect's patterns have no groups just now:
		// under zsh's `shglob` a parenthesis is not a group, so the value
		// `a(b)` did not read as a pattern above and reached the glob layer
		// live, which still knows qualifiers and wrote `unknown file
		// attribute: b`. Measured 2026-10-02 on zsh 5.9.2, `setopt shglob;
		// s='a(b)'; print $s` writes `a(b)` (#5155).
		esc = markLiveBytes(esc, groupSyntax)
	}
	return escapeEqualsMarks(r.markPatternLeavesBehindABrace(r.markGroupSyntaxFromTheValue(esc)))
}

// markLiveBytes puts a backslash in front of every byte of set that no
// backslash already marks.
func markLiveBytes(esc, set string) string {
	if !hasLiveByteOf(esc, set) {
		return esc
	}
	var b strings.Builder
	b.Grow(len(esc) + 2)
	for i := 0; i < len(esc); i++ {
		if esc[i] == '\\' && i+1 < len(esc) {
			b.WriteByte(esc[i])
			b.WriteByte(esc[i+1])
			i++
			continue
		}
		if strings.IndexByte(set, esc[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(esc[i])
	}
	return b.String()
}

// groupSyntax is the three characters that build an extended group: the two
// parentheses that give it its extent and the bar that separates its
// branches. Everything else a pattern is made of is a *leaf* — `*`, `?`, a
// bracket expression — and one dialect keeps the leaves live while making
// these three text. See markGroupSyntaxFromTheValue.
const groupSyntax = "()|"

// markGroupSyntaxFromTheValue is the second half of GlobExpansionResults for
// the one column that answers it in halves: the result of an expansion is
// matched against the filesystem as a pattern, and the group syntax *in* that
// result is not read as syntax.
//
// Measured 2026-09-12 on ksh93u+ 2012-08-01, in a directory holding
// `ice.zsh`, `other.zsh` and one file literally named `ice|other.zsh` — the
// third file is what makes the first two rows falsifiable at all, because
// without it "the group is text" and "the group is a group with one literal
// branch" both leave the word standing:
//
//	L='ice|other'; echo @($L).zsh      ice|other.zsh   ← matched a file
//	B='|'; echo @(ice${B}other).zsh    ice|other.zsh
//	L=ice; echo @($L|other).zsh        ice.zsh other.zsh
//	L='ice*'; echo @($L).zsh           ice.zsh ice|other.zsh
//	L='ic?'; echo @($L).zsh            ice.zsh
//	S='[io]*'; echo $S                 all three
//	L='@(ice|other)'; echo $L.zsh      @(ice|other).zsh — no match
//	Q='@'; echo ${Q}(ice|other).zsh    ice.zsh other.zsh
//
// Row 1 matched a file, so the group is a *group* whose single branch holds a
// literal bar — #1499 was filed as "the construct is not re-read", which is
// right about row 7 and wrong about row 1. Rows 3 to 6 say every other
// metacharacter out of a value is live, inside a group as much as outside
// one. Row 8 is what says the source decides: with only the `@` coming from a
// value and the parentheses written, the group is read.
//
// So the group's shape is the source's and its leaves are the value's, which
// is exactly these three bytes and no others.
//
// The condition surface does not do it — `L='a|b'; [[ a == @($L) ]]` matches
// in ksh93 as in bash — and it is a different path here too: a pattern's
// expansion goes through expansionPattern in pattern.go, which this never
// reaches.
//
// Asked only where the dialect has groups for the syntax to build and the
// value actually carries one of the three live. A shell with no groups reads
// these as text however they arrived, and asking there would refuse a field
// with nothing wrong with it.
func (r *Runner) markGroupSyntaxFromTheValue(esc string) string {
	// Read only where GlobExpansionResults says yes, which is what makes this
	// its second half rather than an axis of its own: a shell that does not
	// match a result against the filesystem at all has no pattern here whose
	// group syntax could count, and asking would refuse a field it was never
	// going to glob. zsh is that shell, and reaches this only for a value
	// that is not a pattern either way.
	if r.sem().GlobExpansionResults != Yes {
		return esc
	}
	// The value is looked at first: it is one scan of bytes nearly every
	// value has none of, and it is asked of every unquoted expansion.
	if !hasLiveByteOf(esc, groupSyntax) {
		return esc
	}
	if !r.lang().ExtendedPattern && !r.lang().PatternAlternation && !r.MatchOption(ExtendedPatternOperators) {
		return esc
	}
	if r.braceGroupSyntaxIsFreed() {
		// Behind a `{` the script wrote unquoted, the same column reads the
		// same three characters the other way round. See
		// interp/bracegroupsyntax.go.
		return esc
	}
	if r.ask(r.sem().ExpansionResultSuppliesGroupSyntax,
		"an expansion result supplying the syntax of a pattern group") {
		return esc
	}
	var b strings.Builder
	b.Grow(len(esc))
	for i := 0; i < len(esc); i++ {
		if esc[i] == '\\' && i+1 < len(esc) {
			b.WriteByte(esc[i])
			b.WriteByte(esc[i+1])
			i++
			continue
		}
		if strings.IndexByte(groupSyntax, esc[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(esc[i])
	}
	return b.String()
}

// hasLiveByteOf reports whether the escaped form carries one of these bytes
// unmarked — a `\(` is already text and raises no question.
func hasLiveByteOf(esc, set string) bool {
	for i := 0; i < len(esc); i++ {
		if esc[i] == '\\' {
			i++
			continue
		}
		if strings.IndexByte(set, esc[i]) >= 0 {
			return true
		}
	}
	return false
}

// resultReadsAsPattern reports whether leaving this result live would let
// something downstream read it as a pattern.
//
// It is not the same question as hasUnescapedMeta, and #1386 is the gap
// between them. An unterminated `[` is deliberately *not* a metacharacter —
// `[ a = a ]` runs the test builtin because of that — but the dialect that
// calls one a bad pattern refuses the field in glob before anything asks
// whether it is a pattern at all. So a value holding `a[1m` had no
// metacharacter to protect, went to the filesystem live, and was rejected
// there; and since `ESC [` opens every ANSI escape sequence, that made any
// unquoted expansion of a value carrying color fatal.
//
// Asking it here rather than relaxing the refusal in glob is what keeps the
// two provenances apart. A literal `print -r -- a[1m` is fatal in that
// dialect and is measured correct, and by the time glob has the field the
// escaping is the only thing that still says where the bracket came from —
// so a fix in glob could only have been one that lost the literal case.
func (r *Runner) resultReadsAsPattern(esc string) bool {
	if hasUnescapedMeta(esc, r.lang().NumericRangePattern, r.lang().PatternAlternation,
		r.lang().ExtendedPattern, r.MatchOption(ExtendedPatternOperators),
		r.lang().CountedPatternGroup, r.slashLeavesABracket, r.emptyBracketCompiles()) {
		return true
	}
	// The second gap of the same shape, and #1331 is the one that opened it.
	// A `|` on its own is not a metacharacter — hasUnescapedMeta does not
	// count one and must not, since a field holding nothing else is not a
	// pattern and is not sent to the filesystem. It becomes one only inside
	// a group, and a group is something the *rest of the word* can supply:
	// once an expansion inside `( … )` is read as an expansion rather than
	// as its own source text, the `|` in its value lands between two
	// alternatives that nobody wrote.
	//
	// Measured on zsh 5.9.2, 2026-09-08, in a directory holding `ice.zsh`,
	// `other.zsh` and one file literally named `ice|x.zsh`:
	//
	//	L="ice|other"; print -r -- ($L).zsh   no matches found: (ice|other).zsh
	//	L="ice|x";     print -r -- ($L).zsh   ice|x.zsh
	//
	// The second row is the discriminating one: the `|` is a character the
	// name has to contain, not a choice between two names. Both follow from
	// GlobExpansionResults, which is why this only reports that the axis is
	// worth asking — the dialects that answer yes still read the `|`.
	//
	// Asked only where the dialect has somewhere for a `|` to mean
	// something. Where there are no groups at all it is text however it
	// arrived, and asking would refuse a field with nothing wrong with it.
	//
	// Dropping that guard survives the suite, and it is an equivalent mutant
	// on the panel rather than a gap — recorded so the next reader does not
	// go looking for the row that would kill it. The only dialect that
	// answers No to the axis is also the only one with bare groups, so every
	// dialect the guard excludes answers Yes and hands back the same live
	// text either way. What it changes is which fields *ask*, and that is
	// only observable in a core with the axis unset, where asking refuses a
	// field holding a `|` and nothing else.
	if (r.lang().PatternAlternation || r.lang().ExtendedPattern) && hasUnescapedByte(esc, '|') {
		return true
	}
	// Composed with the axis rather than short-circuiting it: a dialect that
	// both globs expansion results and calls an unterminated bracket a bad
	// pattern would be right to refuse this field, since there the result
	// really is a pattern. Only the dialect that answers No to the axis
	// reaches the escape below.
	if r.sem().UnterminatedBracket == BracketBadPattern && hasUnterminatedBracket(esc, r.emptyBracketCompiles()) {
		return true
	}
	// And a `]`, in that dialect, which marks a quoted one: a value's `]`
	// must not close a bracket the source opened. See Runner.globEscape.
	if r.sem().UnterminatedBracket == BracketBadPattern && hasUnescapedByte(esc, ']') {
		return true
	}
	// And a group nothing closes, which is #1386's gap arriving through the
	// other bracket. A lone `(` is deliberately not a metacharacter —
	// hasUnescapedMeta asks closesGroup and an unclosed one answers no — so
	// a value holding `a(b` has nothing here to protect it, goes live, and
	// meets the refusal glob.go raises for a pattern that will not compile.
	// Measured on zsh 5.9.2 (`-f`, 2026-09-26): `v='a(b'; print -r -- $v`
	// writes `a(b` at 0 there, because an expansion result is not a pattern
	// in that dialect at all.
	//
	// This became reachable with #4645 and not before: until the group had a
	// refusal in glob there was nothing for a live `(` to run into, which is
	// why the same sentence was needed for `[` one issue earlier and not for
	// this one. Removing it leaves every row of the grid looking right and
	// adds a **second** complaint after the first — `${v#a(b}` reports the
	// operand and then reports the value it handed back.
	return r.badPatternFromAnOpenGroup(esc)
}

func containsAnyOf(s, chars string) bool {
	if len(chars) <= 4 {
		// IFS, nearly always: three characters, asked of a value a few
		// bytes long. strings.IndexByte is a vector search on amd64 that
		// costs more to set up than these comparisons do (#6496).
		for i := 0; i < len(s); i++ {
			for j := 0; j < len(chars); j++ {
				if s[i] == chars[j] {
					return true
				}
			}
		}
		return false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(chars, s[i]) >= 0 {
			return true
		}
	}
	return false
}

// reportBadSubstitution diagnoses an operator the grammar did not recognize,
// deferred here by the dialect: said only now that the expansion is reached,
// the way bash, dash and zsh treat a bad substitution.
//
// Two things about it are the dialect's. What the sentence *names* — the
// expansion, the word, or the run of the word that shares its quoting — and,
// for the `@` family in a grammar that has it, whether the letter is checked
// at all when the name has no value.
func (r *Runner) reportBadSubstitution(e *syntax.ParamExpr) {
	if e.BadTransform && !r.transformHasValue(e) &&
		r.ask(r.sem().TransformLetterCheckedOnlyWhenValued,
			"whether a transformation's letter is checked on a name with no value") {
		// Nothing to transform, so nothing to refuse: the expansion is
		// empty, the status is untouched and no diagnostic is written.
		return
	}
	// The fallback wording is the one dialect that names the construct; the
	// others' own wordings carry no verb at all — except the dialect whose
	// BadSubstitution is a parse-time syntax error, which words the deferred
	// report separately.
	w := r.diag().BadSubstitutionAtRun
	if w == "" {
		w = r.diag().BadSubstitution
	}
	if r.diag().BadSubstitutionIsLocatedAtTheReader && r.readerStoodAt > 0 && !r.runText.borrowed {
		// Placed where the reader stood rather than where the command
		// began. See Diagnostics.BadSubstitutionIsLocatedAtTheReader.
		saved := r.line
		r.line = r.readerStoodAt
		defer func() { r.line = saved }()
	}
	r.diagf("%s\n", Wording(w, "${%[1]s}: bad substitution", r.badSubstitutionSubject(e)))
	if e.BadTransform {
		// The family exists here and only the letter was wrong, which makes
		// this a failed *expansion* rather than a word that could not be
		// read — measured to carry the status a failed expansion carries,
		// which in one dialect depends on how the shell was started.
		r.fatalExpansionQuiet()
		return
	}
	r.expandErr = true
}

// badSubstitutionSubject is the text this dialect's bad-substitution sentence
// names.
func (r *Runner) badSubstitutionSubject(e *syntax.ParamExpr) string {
	names := r.diag().BadSubstitutionNames
	if names == NamesTheExpansion {
		return e.Src
	}
	var text string
	switch {
	case names == NamesTheWholeWord:
		// The outermost word, because that dialect names the word the
		// command line holds however deeply the failure was nested:
		// `"${u:-${x@Z}}"` and `"${v#x${x@Z}y}"` are each blamed entire,
		// measured on ksh93 2026-09-12.
		text = syntax.PrintWord(r.expandingOuterWord)
		if text != "" {
			// An assignment's value is blamed with the assignment in front
			// of it: `x=${a@Z}` and `x+=pre${?x}` are named whole, measured on
			// ksh93u+ 2026-10-03, where an array literal's element is not.
			text = r.assignmentWrittenBefore(r.expandingOuterWord, text) + text
		}
	case r.expandingArith != "" && r.diag().BadSubstitutionInArithmeticNamesTheExpression:
		// Inside an arithmetic expansion the run is the expression itself,
		// blanks and all. See the field.
		return r.expandingArith
	case r.diag().BadSubstitutionRunIsListed:
		// The run as this shell lists it. See the field.
		text = syntax.PrintWordQuotingRunWith(r.expandingWord, r.expandingSpan, r.functionLayout)
	default:
		text = syntax.PrintWordQuotingRun(r.expandingWord, r.expandingSpan)
	}
	if text == "" {
		// Reached from something that is not a word — a `case` subject read
		// another way, a caller of its own. The expansion is then all there
		// is to name, spelled as the wording expects to receive it.
		return "${" + e.Src + "}"
	}
	return text
}

// assignmentWrittenBefore is the `name=` or `name+=` an assignment's value is
// written behind, or nothing when w is not such a value. A value word starts
// where its assignment does, so the name is read off the source at w's own
// position, and a word that already spells it — `echo a=${x}` — gets nothing.
func (r *Runner) assignmentWrittenBefore(w *syntax.Word, printed string) string {
	if w == nil {
		return ""
	}
	text, _ := r.textInForce()
	i := int(w.Start.Offset)
	if i < 0 || i >= len(text) || !isNameStartByte(text[i]) {
		return ""
	}
	j := i
	for j < len(text) && isNameByte(text[j]) {
		j++
	}
	if j < len(text) && text[j] == '+' {
		j++
	}
	if j >= len(text) || text[j] != '=' {
		return ""
	}
	prefix := text[i : j+1]
	if strings.HasPrefix(printed, prefix) {
		return ""
	}
	return prefix
}

// transformHasValue reports whether the name a `@` operator was written on has
// anything to transform.
//
// A *list* has one when it is not empty: `a=()` and no positional parameters
// are both nothing to transform, measured, where an empty *string* is a value
// and is refused. So the two spellings cannot share one test.
func (r *Runner) transformHasValue(e *syntax.ParamExpr) bool {
	if e.Index != nil && r.wholeArrayIndex(e) {
		elems, ok := r.arraySubscript(e)
		return ok && len(elems) > 0
	}
	if e.Index == nil && wholeArraySubscript(e.Name) {
		return len(r.params()) > 0
	}
	_, set, _ := r.paramSource(e)
	return set
}

// expandParam handles the forms this slice implements.
func (r *Runner) expandParam(e *syntax.ParamExpr) string {
	if e == nil {
		return ""
	}
	if r.refusedAtExpansion(e) {
		// A parse failure the parser carried here rather than raising where
		// it was found. Ahead of Bad, because a node holding one was never
		// read far enough for any other field on it to mean anything.
		return ""
	}
	if e.Bad {
		r.reportBadSubstitution(e)
		return ""
	}
	if !r.namesTheOtherArray(e) || r.refusesAListAsAName(e) || r.refusesANestedNonName(e) {
		return ""
	}
	if read, ok := r.nestedOperatorText(e); ok {
		// The inner's text read as the inside of this `${…}`. See
		// nestedOperatorText.
		if read == nil {
			return ""
		}
		r.reevalDepth++
		defer func() { r.reevalDepth-- }()
		return r.expandParam(read)
	}
	if refused, empty := r.undeclaredIndirection(e); refused || empty {
		return ""
	}
	r.referredToParameter(e.Name)
	if r.refuseAbsentParameter(e) {
		// A parameter a module of this shell's names and this shell has not
		// got. Refused by name rather than expanded to nothing, and refused
		// *here* rather than where a value would be fetched — see
		// absentparam.go for why the fetch is the wrong place.
		return ""
	}
	// `${a[1].p}` is the plain name `a[1].p`, and the scalar path needs the
	// rewrite for the same reason the list path does: every shape below is
	// read off the node. The two paths make it separately because they are
	// entered separately — expandAtList answers and returns for the shapes
	// that yield fields, and everything else arrives here having never seen
	// it. See interp/subcompound.go.
	if named, ok := r.elementMemberAsAName(e); ok {
		e = named
	}
	// `${e[k]}` through a reference aimed at `a[x]`, in the column where that
	// is `${a[x][k]}`. See interp/namerefelementread.go (#7366).
	if chain, ok := r.elementReadThroughAnElementReference(e); ok {
		e = chain
	}
	if e.HasFlags {
		// Normally intercepted in expandAt; reached directly where a single
		// word must result — a pattern operand, say — which is the manual's
		// final rule: the words are rejoined with the first character of
		// IFS.
		return r.flaggedScalar(e)
	}
	// `${+name}` is the is-it-set question, answered before anything reads a
	// value: it takes the same source every conditional expansion takes, and
	// it deliberately does *not* reach the nounset check below — asking
	// whether a name is set without tripping `set -u` is the whole of what
	// the construct is for.
	if setTestAnswers(e) {
		defer r.askWhetherSet(e)()
		_, set, _ := r.paramSource(e)
		return setTestResult(set)
	}
	// `${#v#a}` is the length of what the operator *leaves* — 2, not 3 —
	// in the one grammar that accepts the pairing at all. The operator was
	// being dropped on the floor: the length block below answered from the
	// untouched value and returned, so a script computing a trimmed length
	// got the untrimmed one and carried on. Nothing said so, and every other
	// shell refuses the expansion outright, so the number was nobody's.
	//
	// Answered by recursion rather than by a second copy of the operator
	// machinery: the same node without its length is exactly the expansion
	// whose result is being measured, so every operator reaches this for the
	// same reason it reaches anything else, and a later fix to one is a fix
	// to both. Measured across every operator this grammar has — the trims,
	// the substring, the replacement, the four conditionals and the element
	// exclusion — and the rule is uniform: apply, then measure.
	//
	// Before any value is read, which is the whole reason it is here and not
	// beside the length block. paramSource expands a nested expansion's
	// words, so intercepting after it would run `${#${v}#a}`'s inner
	// substitution once for the length and once for the operator — and a
	// command substitution in there has side effects that must happen once.
	//
	// The pairing itself is a grammar question and is settled there: the
	// four shells that refuse it never build this node, so reaching here
	// means the dialect accepts it and there is nothing to ask.
	if e.Length && e.Op != syntax.ParamNone {
		return r.lengthOfAnOperatorResult(e)
	}
	// `${#${a[@]}}` is the number of fields the inner came to, not the length
	// of the text they join to — measured, `a=(hello); ${#${a[@]}}` is 1
	// where `s=hello; ${#${s}}` is 5, so one field is not the answer either.
	// The list-ness is the inner's shape, which nestedWords already reports,
	// and the count is taken here rather than after paramSource because that
	// function expands the inner: asking twice would run a command
	// substitution in there twice.
	if e.Length && e.Inner != nil {
		return r.lengthOfANestedExpansion(e)
	}
	// An array subscript supplies a value too, and the operators apply to it
	// exactly as they do to a variable. That is what the comment said before
	// this function returned here instead: every operator was skipped, so
	// `${a[0]#h}` on `hello` came back `hello`, and so did `${a[0]/l/L}`,
	// `${a[0]%%o}` and `${a[0]:1}` — silently, with status 0. The same
	// mistake the positional-parameter path made and was fixed for.
	var (
		value     string
		set       bool
		subscript bool
	)
	// The same rewrite paramSource makes, made before the length block:
	// `${#r}` on a reference aimed at `a[@]` is the element *count*, and the
	// subscript is what says so. The count is the one braced spelling that
	// still wants it — every other operator here applies to the join, which
	// is what the scalar path below produces. See
	// Runner.namerefSplicesItsArray.
	if aimed, ok := r.namerefSplicesItsArray(e); ok {
		e = aimed
	}
	if e.Index != nil && e.Inner == nil {
		// A subscript on a *name*. The same brackets after a nested
		// expansion index what the inner came to and are answered through
		// paramSource below, which is the one route that expands the inner:
		// reaching the name path with no name to read measured `${#${a}[1]}`
		// as 0 rather than as the length of the element.
		if n, answered := r.lengthOfASubscriptedName(e); answered {
			return n
		}
	}
	// Whether the parameter is read at all, which a reference that comes
	// back to itself answers No — see the block below.
	circular := false
	// Whether the value is the name an aimed reference yields to an operator,
	// which is not read either — see the block below.
	yieldedName := false
	// What an aimed reference points at, kept for the two readings below
	// that need it once a **subscript** is written: the name the dialect
	// yielding a name answers with, and the name whose declaration the
	// refusal asks after.
	indirectBase, indirectAimed := "", false
	if e.Indirect {
		// The two answers a **reference** gives this spelling, both of them
		// in front of the read below because neither of them reads the
		// value: the target's name, and the refusal a reference with nothing
		// to point at makes. They were below it, and the read is what walks
		// the reference — so a warned reference said the warning on its way
		// to an answer that discards the value, where the shell being
		// measured says nothing at all. Measured 2026-09-18 on bash 5.3.20,
		// `r=OUTER; f(){ local -n r=r; echo "${!r}"; }; f`: the declaration's
		// own two warnings and then none, where this shell had a third
		// (#3122).
		//
		// An expansion that never reads the value must not read it, which is
		// the same shape #3121 found for a `.get` discipline — a hook fired
		// for a read nothing wanted.
		ref, answer, answered := r.answerAnIndirectReference(e)
		if answered {
			return answer
		}
		indirectBase, indirectAimed = ref.base, ref.aimed
		if ref.yielded {
			yieldedName = true
			value, set = ref.base, true
		}
		circular = ref.cycle
	}
	if !e.Indirect {
		// A read **through** a reference with nothing to point at, which is
		// the plain spelling of the refusal the indirection above makes and
		// is in front of the read for the same reason: it never reads the
		// value, and it is ahead of the operators because the reference is
		// measured refusing `${u:-D}` and `${#u}` as squarely as `${u}`. A
		// member path is a use of its base, so `${u.a}` is refused naming
		// `u`. See Diagnostics.NamerefUnaimedUse.
		if r.refusedAnUnaimedBase(e) {
			return ""
		}
	}
	if !circular && !yieldedName {
		restore := r.lengthCountsTheArray(e)
		value, set, subscript = r.paramSource(e)
		restore()
	}

	if !set && !e.Indirect {
		// An indirection's refusal is the **target's** and is asked below,
		// once, after the text has been resolved — asking here as well would
		// write the sentence twice for the one expansion. See #3214.
		r.checkNounset(e)
	}

	// The name the operators see: the parameter's own, until an indirection
	// replaces it — `${!y@a}` reports the attributes of the *target*,
	// measured, so the transformations that read attributes need the name
	// the value came from rather than the one written.
	name := e.Name
	if yieldedName {
		// The target, whose name is the value: `${!x@a}` describes it.
		name = indirectBase
	}
	if e.Indirect && !yieldedName {
		// The two answers a **reference** gives are above, in front of the
		// read, because neither of them reads the value. What is left here
		// is the indirection proper, which does.
		//
		// `${!x}` reads x, then reads *that* as a name — in bash. ksh93
		// parses the same text and yields the name itself, so the grammar
		// having accepted it is not enough to know what it means.
		if r.ask(r.sem().IndirectionYieldsName, "${!x} yielding the name") {
			return r.yieldedIndirectName(e, set, indirectBase, indirectAimed)
		}
		if refused := r.refuseIndirection(e, value, set, indirectBase); refused {
			return ""
		}
		name, value, set = r.readThroughTheIndirection(e, name, value, set)
	}

	if e.Length {
		return r.lengthOfAValue(e, value)
	}

	// The colon extends the test from "unset" to "unset or empty". That one
	// rule is the whole difference between the two rows of conditionals.
	//
	// Read for the four operators that have a test and not before the
	// switch, because a colon-less test on `$@` asks an axis: computing it
	// for every expansion would put that question in front of `${@}` and
	// `${@%x}`, which no shell disagrees about. See conditionalFires.
	fires := false
	switch e.Op {
	case syntax.ParamDefault, syntax.ParamAssign, syntax.ParamAlternate, syntax.ParamError:
		fires = r.conditionalFires(e, value, set)
	}
	// An operand the parser could not read is this expansion's failure and
	// not the file's, and it is a failure only where the expansion **reaches**
	// the operand — which is why it is asked after the test above and not
	// before it. See ParamExpr.OperandUnreadable.
	if e.OperandUnreadable != nil && reachesItsOperand(e, fires) {
		r.refuseUnreadableOperand(e)
		return ""
	}
	r.payOutwardValueOperator(e, value, set)

	switch e.Op {
	case syntax.ParamNone:
		return value
	case syntax.ParamDefault:
		if fires {
			return r.joinWord(e.Arg)
		}
		return value
	case syntax.ParamAssign:
		if fires {
			return r.storeAFiredDefault(e, name, subscript)
		}
		return value
	case syntax.ParamAssignAlways:
		// No test at all, which is the whole of what makes this a different
		// operator: `fires` above is not consulted and there is no
		// non-firing side to return `value` on.
		return r.assignAlways(e, subscript)
	case syntax.ParamAlternate:
		if fires {
			return ""
		}
		return r.joinWord(e.Arg)

	case syntax.ParamError:
		if fires {
			// Fatal in all four, and with the same four statuses an unset
			// parameter under `set -u` gets — so it goes through the same
			// door rather than carrying a status of its own.
			// The subject is the name as written, with the brackets of a
			// written subscript on it and an indirection's `!` in front of
			// it. See Runner.paramErrorSubject, which holds the panel and
			// the one column that names the array instead (#3241).
			r.fatalParamError("%s\n", Wording(r.diag().ParamErrorMessage, "%[1]s: %[2]s",
				r.paramErrorSubject(e), r.paramErrorWord(e, set)))
			return ""
		}
		return value

	case syntax.ParamTrimPrefix, syntax.ParamTrimPrefixLong,
		syntax.ParamTrimSuffix, syntax.ParamTrimSuffixLong:
		return r.trimWith(value, r.patternOf(e.Arg), e)

	case syntax.ParamReplace:
		return r.replaceWith(value, r.patternOf(e.Arg), e)

	case syntax.ParamSubstring:
		if !set && !rangeIsLiteral(e) && r.ask(r.sem().SubstringOfAnUnsetNameEvaluatesNothing,
			"a substring of an unset parameter reading its offset and length") {
			return ""
		}
		return r.substringRange(value, e)

	case syntax.ParamExclude, syntax.ParamSetDifference, syntax.ParamSetIntersection,
		syntax.ParamElementReplace:
		return r.reshapeScalar(e, value)

	case syntax.ParamUpper, syntax.ParamLower, syntax.ParamToggle,
		syntax.ParamUpperFirst, syntax.ParamLowerFirst, syntax.ParamToggleFirst:
		return r.changeCase(value, e)

	case syntax.ParamTransform:
		return r.transformParam(e, name, value, set)
	}
	// Anything else is left empty rather than guessed at.
	return ""
}

// flaggedScalar is the words of e's flag group joined into one with the
// first character of IFS, or nothing where the group refused.
func (r *Runner) flaggedScalar(e *syntax.ParamExpr) string {
	words, _, _, ok := r.flaggedWords(e, splitNever, false, nil)
	if !ok {
		return ""
	}
	return strings.Join(words, r.ifsFirst(r.ifs()))
}

// refusedAnUnaimedBase refuses e's read through a reference with nothing to
// point at, and reports that it did.
func (r *Runner) refusedAnUnaimedBase(e *syntax.ParamExpr) bool {
	aimless, unaimed := r.unaimedReferenceBase(e.Name)
	if !unaimed {
		return false
	}
	r.refuseUnaimedReference(aimless, "")
	// What it costs is FailedExpansionAbandonsTheLine's question,
	// which expandErr puts to it — exactly as the indirection's
	// refusal above does.
	r.expandErr = true
	return true
}

// readThroughTheIndirection is Runner.expandParam's `${!name}` read: value,
// the text the written parameter holds, resolved as the parameter reference
// it spells. name comes back as that text where there was one to resolve.
func (r *Runner) readThroughTheIndirection(e *syntax.ParamExpr, name, value string, set bool) (string, string, bool) {
	if !set || value == "" {
		// Nothing to resolve, so there is no target and the operators see
		// an **unset** parameter — which is what they saw before the
		// early return that used to be here, and what bash 3.2.57 does.
		// Measured 2026-09-16 with `unset u` and `b=''`: `${!u-D}` and
		// `${!b-D}` are `D` there, `${!u?m}` is `!u: m` and `${!b+S}` is
		// empty. Returning the empty string instead answered every one of
		// them at status 0, matching neither bash column — and
		// `${!a[9]?m}` is `!a[9]: m` in **both**, which is the row that
		// says this is a missing refusal rather than a wording (#3214).
		//
		// bash 5.3.20 refuses the unresolvable text outright — `u:
		// invalid indirect expansion` and `: invalid variable name` — and
		// that is Runner.refuseIndirection, asked above; what arrives here
		// is a name that was declared and holds nothing, which 5.3 answers
		// the same way 3.2 does.
		value, set = "", false
	} else {
		name = value
		// The text is read as the **parameter reference** it spells and
		// not as a plain variable name, so a positional parameter, a
		// special parameter and a subscripted element all resolve. See
		// interp/indirectread.go, which holds the panel.
		value, set = r.indirectTargetValue(e, name)
	}
	if !set {
		// `set -u` is about the read that produced the value, which for
		// an indirection is this one and not the outer name's. Asked of
		// the node as *written*, so the operator guard inside — `${!v-d}`
		// supplies a value and is no error — is the same one every other
		// expansion gets, and the subject carries the `!`. Measured, a
		// set `v` naming an unset parameter ends the script in both bash
		// columns where this answered the empty string at status 0
		// (#3214).
		r.checkNounset(e)
	}
	return name, value, set
}

// indirectReference is what Runner.answerAnIndirectReference learned of the
// reference a `${!name}` walks: the name it is aimed at, whether it is aimed,
// whether it comes back to itself, and whether the name it is aimed at is
// the value an operator acts on.
type indirectReference struct {
	base                  string
	aimed, cycle, yielded bool
}

// answerAnIndirectReference is the part of Runner.expandParam's `${!name}`
// that a reference answers without reading a value: the target's name, the
// name of a reference aimed at itself, and the refusal of one aimed at
// nothing. answered reports that answer is the expansion's.
func (r *Runner) answerAnIndirectReference(e *syntax.ParamExpr) (ref indirectReference, answer string, answered bool) {
	target, cycle, aimed := r.namerefWalk(e.Name)
	ref.base, ref.aimed = target, aimed
	// **A written subscript is not swallowed by the reference.** The
	// target's name is what the *bare* spelling answers; `${!ref[2]}` is
	// an ordinary indirection of `ref[2]`, which the reference is
	// followed for like any other read. Measured 2026-09-23 on bash
	// 5.3.20 with `declare -n foo=bar; bar=(x y z); z=ZZ`:
	//
	//	${!foo}        bar          the target's name
	//	${!foo[2]}     ZZ           bar[2] is `z`, and `z` holds ZZ
	//	${!foo[0]}     []           bar[0] is `x`, which nothing set
	//
	// and ksh93u+ 2012-08-01, which yields the name rather than taking
	// the indirection, keeps the subscript too: `${!foo[2]}` is `bar[2]`
	// there and `${!foo}` is `bar`. So neither column discards it — this
	// shell answered `bar` to all three, which is the target's name with
	// the subscript dropped on the floor (#4178).
	if aimed && e.Index == nil {
		// A name reference answers with the name it points at, which is
		// not the double read the same spelling means for an ordinary
		// parameter: `v=1; typeset -n r=v; echo "${!r}"` is `v` in bash
		// 5.3.15 and ksh93u+ alike, where reading twice would have gone
		// looking for a parameter called `1`. The chain is followed to
		// the end — `typeset -n s=r` answers `v` and not `r` — which is
		// what namerefTarget already does for every reader. See
		// interp/nameref.go.
		//
		// Ahead of the axis below because it is not that question: this
		// is the same answer in the dialect that reads `${!x}` as the
		// name and in the one that reads it as an indirection.
		if e.Op == syntax.ParamAlternate {
			// The answer is a name, set and never empty, so `+` and
			// `:+` give the word. See interp/indirectalternate.go.
			return ref, r.joinWord(e.Arg), true
		}
		if e.Op == syntax.ParamNone {
			return ref, target, true
		}
		// Any other operator acts on that name as the value, and a
		// transformation that describes a name describes the target.
		// Measured 2026-12-28, `-c`, five runs a row, every run
		// identical, as `y=v; declare -n x=y` (`typeset -n` on ksh93):
		//
		//	${!x#y}  empty      ${!x/y/Q}  Q      ${!x:0:1}  y
		//	${!x-d}  y          ${!x^^}    Y      (bash 5.3.20)
		//	${!x@Q}  'y'        ${!x@a}    x, after `export y`
		//	${!x@A}  declare -x y='y'
		//
		// on bash 5.3.20, and the first row of four the same on
		// ksh93u+ 2012-08-01, where this answered `y` to every one of
		// them (#7989).
		ref.yielded = true
	}
	// A reference with **nothing to point at** is the one state neither
	// refusal below can reach, and both shells that spell a reference
	// refuse it. Here it answered the empty string at status 0, which
	// reads exactly like a reference aimed at a name holding nothing —
	// and `declare -n out; some_fn out` before the call is an ordinary
	// way for a script to be in that state. See
	// Diagnostics.IndirectionUnaimedReference, where the panel is.
	//
	// Ahead of the operators too, which is measured rather than assumed:
	// `${!u-DEF}` and `${!u:?msg}` are the same refusal in bash 5.3.20,
	// so the word behind the operator never stands in for the value.
	// `!indirectAimed`, because an **aimed** reference now reaches here
	// whenever a subscript was written — the answer above is the bare
	// spelling's — and this refusal is for a reference with nothing to
	// point at, which an aimed one is not.
	// A reference aimed at **its own name** is aimed, and the name it
	// points at is its own: measured 2026-12-27 on ksh93u+, `function f {
	// typeset -n x=x; echo "<${!x}>"; }; f` is `<x>` with a global `x`
	// and without one, where this said `no reference name` (#7961). Asked
	// of the dialect that yields the name, because bash reads the same
	// text as an indirection and refuses it as `invalid indirect
	// expansion`, which is the circular answer below.
	if e.Index == nil && r.selfNameref(e.Name) && r.ask(r.sem().IndirectionYieldsName, "${!x} yielding the name") {
		if e.Op == syntax.ParamAlternate {
			return ref, r.joinWord(e.Arg), true
		}
		return ref, e.Name, true
	}
	if w := r.diag().IndirectionUnaimedReference; w != "" && !ref.aimed && r.isNameref(e.Name) {
		r.diagf("%s\n", Wording(w, "", e.Name))
		// What it costs the script is FailedExpansionAbandonsTheLine's
		// question — bash gives up the rest of the line and runs the
		// next, ksh93 ends the script at 1 — which expandErr already
		// puts to it, exactly as refuseIndirection's two sentences do.
		r.expandErr = true
		return ref, "", true
	}
	// And a reference that comes back to **itself** is the third state,
	// which has no target to answer with and must still not read: the
	// read walks the loop again and warns about it on the way to a value
	// this expansion discards. Measured on bash 5.3.20 — the
	// indirection is refused in exactly the words a name nothing
	// declared gets, and no warning is written for it.
	//
	// Behind the unaimed refusal above rather than in front of it,
	// because that is the order the two were asked in when both stood
	// behind the read: a circular reference is not an aimed one, so the
	// refusal saw it first.
	ref.cycle = cycle
	return ref, "", false
}

// lengthOfAnOperatorResult is Runner.expandParam's `${#name<op>}`: the length
// of what the operator leaves, counted before any value is read.
func (r *Runner) lengthOfAnOperatorResult(e *syntax.ParamExpr) string {
	inner := *e
	inner.Length = false
	if n, counted := r.operatorResultCount(&inner); counted {
		if r.unspecified {
			return ""
		}
		return itoa(n)
	}
	// The deferred `:s` source is what is counted, `$` and all, where the
	// word loop is expanding this expansion: `${#s:s/a/${b}/}` on `xa.y`
	// is 7. A live mark is not a character. See pendingMark.
	if r.liveMarksFor == e {
		r.liveMarksFor = &inner
		defer func() { r.liveMarksFor = e }()
	}
	n := r.stringLength(strings.ReplaceAll(stripLiveMarks(r.expandParam(&inner)), pendingMark, "$"))
	if r.unspecified {
		// The same guard the plain length keeps: an unanswered axis
		// underneath has already spoken, and a number on top of it would
		// read as an answer.
		return ""
	}
	return itoa(n)
}

// storeAFiredDefault is Runner.expandParam's `${name:=word}` once the test has
// fired: the word stored, in the element where subscript says one was
// written and on the name an indirection read where it is one, and what the
// expansion then comes to. name is the parameter the indirection resolved to.
func (r *Runner) storeAFiredDefault(e *syntax.ParamExpr, name string, subscript bool) string {
	if r.bareSubscriptSecondReadRefuses(e) {
		// A second read of a subscript that named the bare element,
		// landing anywhere else, and the store has nowhere to go:
		// measured 2026-12-25 on ksh93u+, `i=0; echo ${x[i++]:=v}`
		// is `${x[i++]:=v}: bad substitution` at 1 with `i=2`, over
		// `x=(a b c)` as well. See
		// Semantics.AssignOperatorStoresWhereTheReadLanded (#7652).
		r.reportBadSubstitution(e)
		return ""
	}
	// Where the read landed, taken before the word is expanded: the
	// word is a span of its own, and reading it lets go of this
	// expansion's holds. See storeWhereTheReadLanded.
	landed, afresh := r.storeWhereTheReadLanded(e)
	v := r.substitutedWordText(e.Arg)
	// The side effect that outlives the expansion — and with a
	// subscript it belongs to the *element*. Assigning to the name
	// would replace the whole array with one string, which is worse
	// than the nothing this used to do.
	// Put back rather than cleared: the text of `(( ))` holds the
	// mark around this store. See storingInArithCommandText.
	outerStoring := r.storingThroughExpansion
	r.storingThroughExpansion = true
	defer func() { r.storingThroughExpansion = outerStoring }()
	if subscript {
		givingUpBefore := r.givingUpAlready()
		r.assignSubscript(e, v, landed, afresh)
		if !givingUpBefore && r.givingUpAlready() {
			// Refused, and nothing was stored: the expansion comes
			// to nothing rather than to the word. Measured
			// 2026-12-25 on zsh 5.9.3, `set -x; readonly a; ((
			// b=15 + ${a[1]:=x}0 ))` traces `b=15 +` with the
			// expansion empty (#7192).
			return ""
		}
		if listed, ok := r.firedWholeArrayStoreRereads(e, v); ok {
			// The list read again, not the word. See
			// Semantics.AFiredWholeArrayStoreYieldsTheList.
			return r.expandParam(listed)
		}
		return v
	}
	// Through an indirection the store lands on the name the
	// parameter holds, which is the name read above: measured
	// 2026-12-02 on bash 5.3.20, `r=a; : ${!r:=y}` leaves `a=y` and
	// `r` alone, and a readonly `a` refuses it (#7480).
	target := e.Name
	if e.Indirect {
		target = name
		if !isNameLike(target) && r.diag().IndirectionNotAName != "" {
			// A positional, special or subscripted reference reads
			// through the indirection and is no name to store to:
			// `r='a[1]'` and `r=1` are `a[1]: invalid variable
			// name` and `1: invalid variable name` at 1 on every
			// route, the refusal an empty `r` meets above.
			r.diagf("%s\n", Wording(r.diag().IndirectionNotAName, "", target))
			r.expandErr = true
			return ""
		}
	}
	if !r.assignableTarget(e.Op, target) {
		return ""
	}
	r.storeThroughExpansion(target, v)
	return r.assignedThrough(target, v)
}

// yieldedIndirectName is Runner.expandParam's `${!x}` in the dialect where it
// yields the name rather than reading it: the written name, with its
// subscript, on the reference's target where indirectAimed says it is aimed
// at indirectBase. set is whether the written parameter is set.
func (r *Runner) yieldedIndirectName(e *syntax.ParamExpr, set bool, indirectBase string, indirectAimed bool) string {
	if !r.indirectNameIsSet(e, set) {
		// The value is never read in this dialect, so the refusal is
		// the *written* parameter's — which is what it was before the
		// check moved below, and the reason it is repeated here.
		// Measured 2026-09-16, ksh93u+ under `set -u` refuses
		// `${!v}` with `v: parameter not set`.
		r.checkNounset(e)
		if r.indirectNameRefusedUnderNounset(e) {
			return ""
		}
	}
	if e.Op == syntax.ParamAlternate {
		// The operator acts on what the expansion yields, which is a
		// name: always set and never empty, so `+` and `:+` give the
		// word. See interp/indirectalternate.go.
		return r.joinWord(e.Arg)
	}
	// The name *with its subscript*, which is what was written and
	// what that shell answers: measured 2026-09-14, ksh93u+ gives
	// `a[0]` for `${!a[0]}` and `w[k]` for `${!w[k]}`, and `a[1]`
	// for `${!a[$i]}` with `i=1` — the subscript expanded, since the
	// answer is the text the expansion resolved to and not the
	// characters in the source.
	if e.Index != nil {
		// On the **target** where the name is a reference, for the
		// reason Runner.expandParam gives: ksh93u+ answers `bar[2]` to
		// `${!foo[2]}` with `foo` aimed at `bar`, and `a[0]` where
		// nothing is aimed at all.
		base := e.Name
		if indirectAimed {
			base = indirectBase
		}
		return base + "[" + r.yieldedSubscript(base, e.Subscript()) + "]"
	}
	return e.Name
}

// lengthOfAValue is Runner.expandParam's `${#name}` once value has been read:
// the count of the positional parameters, of an array's elements where the
// dialect counts them, and otherwise the length of value.
func (r *Runner) lengthOfAValue(e *syntax.ParamExpr, value string) string {
	// `${#@}` is the number of parameters, not the length of anything —
	// so the length question is answered once, here, and specialParam
	// supplies only the value.
	if e.Name == "@" || e.Name == "*" {
		return itoa(r.specialLength())
	}
	if _, isArr := r.arrayElementCount(e.Name); isArr &&
		r.ask(r.sem().ArrayLengthWithoutSubscriptIsCount, "`${#a}` of an array counting elements") {
		// One dialect counts the elements where the others measure the
		// scalar the bare name yields.
		//
		// Asked for *every* array, one element included, and that is a
		// correction: the reading was skipped at one element on the
		// grounds that such an array is its own element either way,
		// which is true of the value and false of its length. `a=(hello)`
		// is `${#a}` of 1 in the shell that counts and 5 in the shells
		// that measure, and answering 5 for both was a plausible number
		// at status 0 — the failure this codebase minds most. It reached
		// `$functions` with one function defined, where the count is what
		// a script is asking for (#1060).
		n, _ := r.arrayElementCount(e.Name)
		return itoa(n)
	}
	n := r.stringLength(value)
	if r.unspecified {
		return ""
	}
	return itoa(n)
}

// lengthOfASubscriptedName is Runner.expandParam's subscript on a name, asked
// before any value is read: the count of a whole array, and the length a
// `${#a[…]}` asks for. answered is false where the expansion goes on to be
// read as a value.
func (r *Runner) lengthOfASubscriptedName(e *syntax.ParamExpr) (n string, answered bool) {
	if n, counted := r.wholeArrayCount(e); counted {
		// The same answer the block below gives, without the list.
		r.subscriptBeforeTheFirst = false
		r.checkNounsetCount(e)
		return itoa(n), true
	}
	elems, ok := r.arraySubscript(e)
	if !ok || !e.Length {
		// nil rather than empty is what says the element was not there:
		// an element holding "" is set, and `${a[0]:-d}` has to tell the
		// two apart.
		return "", false
	}
	// The count is taken in front of every refusal below, so
	// `set -u` is asked here or nowhere. See
	// checkNounsetLength (#2980).
	r.checkNounsetLength(e, elems)
	// And the list-shaped subscript that check skips on
	// purpose, which is a count and has three answers of its
	// own. See checkNounsetCount (#3125).
	r.checkNounsetCount(e)
	// `${#a[@]}` is the number of elements; `${#a[0]}` is the
	// length of one. The subscript decides which question was
	// asked, which is why this is here rather than below.
	//
	// A range asks the same question `[@]` does when it names
	// elements and the same one `[0]` does when it names
	// characters: measured, `${#a[1,2]}` on `(aa bb cc)` is 2
	// and `${#s[2,4]}` on `hello` is 3.
	if r.subscriptYieldsAList(e) && !r.wholeSubscriptMeasuresAScalar(e) {
		// With the counted slots no listing showed. See
		// interp/countedslot.go.
		return itoa(len(elems) + r.unlistedSlots(e)), true
	}
	return itoa(r.stringLength(strings.Join(elems, ""))), true
}

// lengthOfANestedExpansion is Runner.expandParam's `${#${…}}`: the count of
// the fields the inner came to where it came to a list, and otherwise the
// length of its text.
func (r *Runner) lengthOfANestedExpansion(e *syntax.ParamExpr) string {
	if name, isRef := r.nestedLengthReference(e); isRef {
		// `${#${(P)h}}` is `${#arr}` — the inner is a *name* and not a
		// value, so the length is the one that name answers and not the
		// one its fields join to. Measured on zsh 5.9.2 with `h=arr`:
		//
		//	arr=(a b c);      ${#${(P)h}}   3   the element count
		//	ARR=(x y);        ${#${(UP)h}}  2   the letters rename, so
		//	                                   this measures `ARR`
		//	typeset -A tab=(k1 v1 k2 v2)
		//	nt=tab;           ${#${(P)nt}}  2   an association counts
		//	                                   its pairs
		//	typeset -A one=(a arr); ${#${(P)one[a]}}  3
		//
		// Against 3, 3, 5 and 5 from measuring the joined text, which is
		// a plausible number at status 0 — and the wrong one in the
		// direction a script minds, since `(( ${#${(P)h}} ))` is how a
		// function asks whether the array it was handed the name of has
		// anything in it (#1638).
		//
		// The same split the subscript path already makes: a `(P)` inner
		// is a parameter reference and every other inner is a value. See
		// interp/nestedsub.go.
		// The resolved text may be a *reference* rather than a name —
		// `v='x[@]'` measures the array and not a parameter called
		// `x[@]`, which holds nothing — so the node is built from it.
		// See referenceNode.
		return r.expandParam(r.referenceNode(name, &syntax.ParamExpr{Length: true}, e.Src))
	}
	// The inner is expanded exactly as it would be without the length —
	// the split it is subject to is the one its quoting gives it, and
	// not one a length turns off. See nestedInnerSplit for the
	// measurement that took the claim back out.
	// Unquoted, a list's empty elements are already gone, so `${#${b[@]}}`
	// is 2 with `b=(x '' y)` and `${#${(s.:.)u}}` is 2 with `u=a::b:`,
	// where the quoted form counts 3 and an `=` split's fields count all
	// four (#5312). See unquotedInnerDropsItsEmpties.
	words, set, isList := r.nestedWords(e)
	if isList {
		return itoa(len(words))
	}
	if set && e.Index != nil && r.nestedEmptiesAreGhosts(e) {
		// One element picked out of a nested list, and it is one of the
		// list's ghosts: `"${#${b[@]}[2]}"` is 1 with `b=(xyz "" y)`,
		// where an element that is not there — `[5]`, or a search that
		// found nothing — is 0. See Runner.nestedEmptiesAreGhosts.
		words = ghostsAsOneUnit(words)
	}
	return itoa(r.stringLength(strings.Join(words, "")))
}

// rangeIsLiteral reports whether a substring's offset and length are written
// as plain numbers, so reading them can neither fail nor change anything and
// a name with no value comes to the empty string whether or not they are
// read. That is what keeps SubstringOfAnUnsetNameEvaluatesNothing from being
// asked about `${u:1}`, which no shell disagrees about.
func rangeIsLiteral(e *syntax.ParamExpr) bool {
	plain := func(w *syntax.Word, text string) bool {
		if w == nil {
			return true
		}
		t := strings.TrimSpace(text)
		if t == "" {
			// Nothing written, which every shell reads as no number at all
			// without an expression to evaluate.
			return true
		}
		t = strings.TrimPrefix(t, "-")
		if t == "" {
			return false
		}
		for i := 0; i < len(t); i++ {
			if t[i] < '0' || t[i] > '9' {
				return false
			}
		}
		return true
	}
	return plain(e.Arg, e.ArgText) && plain(e.Arg2, e.Arg2Text)
}

// reachesItsOperand reports whether an expansion whose test has already been
// taken will go on to read its operand.
//
// Only the operators whose operand is a *word* are here, because they are the
// only ones an unreadable operand can belong to: a pattern and a substring
// offset are read as words of their own, where a quote quotes and the second
// reading never happens. `${v#'$('}` and `${v/'$('/x}` are `xay` in bash 5.3,
// bash 3.2 and ksh93 alike, which is what says those two are not this.
func reachesItsOperand(e *syntax.ParamExpr, fires bool) bool {
	switch e.Op {
	case syntax.ParamDefault, syntax.ParamAssign, syntax.ParamError:
		return fires
	case syntax.ParamAlternate:
		// The one that reads its operand when the test does *not* fire.
		return !fires
	case syntax.ParamAssignAlways:
		// No test at all — see assignAlways.
		return true
	}
	// The replacement is not here, and that is deliberate rather than an
	// omission: whether its second reading is the one that applies is an
	// axis, so the question is asked where that axis already is. See
	// replacementWord.
	return false
}

// refuseUnreadableOperand reports the operand's failed second read as the
// failed expansion it is.
//
// The same pair arithSpanValue raises for an expression it cannot read, and
// worded through the same formatter, because it is the same kind of failure:
// a read that could only happen once the run reached the text. What it ends is
// then Semantics.FailedExpansionAbandonsTheLine's to say — bash gives up the
// line and runs the next one, and the other three end the shell.
func (r *Runner) refuseUnreadableOperand(e *syntax.ParamExpr) {
	d := r.diag()
	// Where the failed read *was*, which is what one column names and counts
	// from. The second read of an operand happens when the word expands, so
	// a substitution it opened — one the line's own read could not see,
	// because a `'` quoted it there — is read with the line already behind
	// the shell. That column names the route and writes the line below.
	//
	// Asked of the construct that was open and not of the token the read ran
	// out on: `"${v+'$('}"` and `"${v+'bar}"` both run out on a `'`, and the
	// second holds no substitution at all. See
	// syntax.Error.RanOutInsideACommandSubstitution and
	// Diagnostics.HiddenSubstitutionIsRefusedBelowItsLine (#4201).
	route, inside, onItself := "", false, false
	var se *syntax.Error
	if errors.As(e.OperandUnreadable, &se) {
		inside, onItself = se.RanOutInsideACommandSubstitution, se.RanOutOnACommandSubstitution
	}
	if inside && d.SubstitutionParseFailureNamesTheConstruct {
		route = "command substitution"
	}
	was := r.line
	if inside && d.HiddenSubstitutionIsRefusedBelowItsLine {
		// One line for the operand's own text, which ran out, and one more
		// where what ran out is the substitution's body — a second text,
		// named the same way one line further down. See
		// syntax.Error.RanOutOnACommandSubstitution.
		r.line++
		if onItself {
			r.line++
		}
	}
	r.errf("%s", r.diagLineNamed(route, "%s\n", d.ParseFailure(e.OperandUnreadable)))
	r.line = was
	r.expandErr = true
}

// assignAlways is `${name::=word}`: the word is expanded, stored, and
// substituted, with no test on what the parameter held.
//
// The three steps are in the order the shell that has the construct runs
// them, which is measured rather than assumed. `${#::=$(echo RAN >&2)}` on
// zsh 5.9.2 writes RAN and *then* refuses the name, so the word is expanded
// before the target is checked and a command substitution in it runs even on
// the failing line. Checking first would have been the tidier code and the
// wrong side effect.
func (r *Runner) assignAlways(e *syntax.ParamExpr, subscript bool) string {
	_, afresh := r.storeWhereTheReadLanded(e)
	v := r.substitutedWordText(e.Arg)
	if subscript {
		r.assignSubscript(e, v, subscriptIndexRecord{}, afresh)
		return v
	}
	if !r.assignableParamName(e.Name) {
		return ""
	}
	r.storeThroughExpansion(e.Name, v)
	return v
}

// storeThroughExpansion puts the value an assigning expansion produced where
// its name points.
//
// A run of digits names a *positional parameter*, not a variable spelled with
// digits, and the two are only the same thing until something reads `$#`.
// Storing through setVar left `$#` where it was and put the value in a
// variable that an out-of-range `$1` happened to shadow, so `set --;
// ${1:=new}` read back `new` at `$#` of 0 — and where the positional was
// really there, `set -- p q; ${1::=new}`, the parameter kept `p` while the
// expansion had already substituted `new`. One store, two answers (#1389).
//
// Measured on zsh 5.9.2, the only shell in the panel that assigns a
// positional through an expansion at all — the other five refuse the name,
// which is Semantics.AssignThroughExpansionMayNameAPositional and is asked
// before this is reached:
//
//	set --;      ${1:=new}    $1 is new and $# is 1
//	set --;      ${3:=new}    $3 is new, $1 and $2 are empty, and $# is 3
//	set -- p q;  ${1::=new}   $@ is `new q` and $# is still 2
//	set -- p q;  ${0::=new}   $0 is new and $# is still 2
//
// So a position past the end *widens* the list with empty parameters rather
// than being dropped, which is the half that moves `$#`; and `0` is a
// position like any other to the assignment, though it is the shell's name
// rather than a member of the list and leaves `$#` alone.
// assignedThrough is what an assignment written inside an expansion *yields*,
// which is the value the variable ended up holding and not the word.
//
// The two part company wherever the name carries an attribute that rewrites
// what is stored. Measured 2026-09-22 against bash 5.3.20:
//
//	declare -i a; echo ${a:=4+3}        7      and `declare -p a` is `a="7"`
//	declare -u A; A=; echo ${A:=foo}    FOO    and `A="FOO"`
//
// Both halves were already right here — the variable held `7` and `FOO` — and
// the expansion handed back `4+3` and `foo`, so a line that assigns and reads
// in one breath disagreed with the very next line that read the name.
//
// A positional parameter carries no attributes and cannot be read back by
// name, so it keeps the word it was given.
func (r *Runner) assignedThrough(name, v string) string {
	if isPositional(name) {
		return v
	}
	if stored, ok := r.getVar(name); ok {
		return stored
	}
	return v
}

func (r *Runner) storeThroughExpansion(name, v string) {
	n, ok := positionalIndex(name)
	if !ok || !isPositional(name) {
		// A store that retypes a hidden name takes the word off it. See
		// Runner.storeForgetsARetypedHide.
		end := r.storeForgetsARetypedHide(name)
		r.setVar(name, v)
		end()
		// Marked here rather than at the two operators, which both come
		// through: `${name:=word}` and `${name::=word}` (#6441).
		r.markAnExpansionsStoreForAllexport(name)
		return
	}
	if n < 0 {
		// Too wide for any list: stored nowhere, with the warning the
		// dialect gives every store to such a position. See positionalIndex.
		r.warnATruncatedPosition(name)
		return
	}
	if n == 0 {
		r.Name = v
		return
	}
	for len(r.Params) < n {
		r.Params = append(r.Params, "")
	}
	r.Params[n-1] = v
}

// assignableParamName reports whether an assignment written inside an
// expansion can name this parameter at all, and ends the script when it
// cannot.
//
// A name or a run of digits, and nothing else. Measured 2026-09-07 on zsh
// 5.9.2, which is the only shell in the panel with an operator that assigns
// unconditionally and therefore the only one that reaches this question on
// every parameter:
//
//	${v::=new}   assigns v            a name
//	${1::=new}   assigns $1           a positional
//	${0::=new}   assigns $0           and `0` with it
//	${@::=new}   not an identifier: @
//	${*::=new}   not an identifier: *
//	${#::=new}   not an identifier: #
//	${?::=new}   not an identifier: ?
//	${-::=new}   not an identifier: -
//	${${v}::=x}  not an identifier:    an expansion where the name would be
//
// The last row is why the empty name is refused rather than waved through:
// there is no parameter for the assignment to land on, and the shell says so
// with the name left blank rather than assigning to something invented.
//
// Fatal, and measured fatal: the refusal ends the script at status 1 on all
// three routes — `-c`, a script file and a function body — so it goes through
// fatalExpansion rather than carrying a status of its own.
//
// The wording's fallback is that shell's own, for the reason EqualsNotFound's
// is: a dialect without the grammar never builds a node that reaches here, so
// there is no second answer for the substrate to hold a neutral one against.
// assignableTarget is assignableParamName asked of the names each assigning
// operator actually reaches, and it is one door so the two cannot drift
// apart. They already had: the unconditional `${name::=word}` asked the
// question on both routes through the expander and the conditional
// `${name:=word}` asked it on neither, so `${(U):=abc}` answered `ABC` at
// status 0 where the shell refuses.
//
// **Both operators now ask it of every name**, which is #1541. The
// conditional one used to ask only about the *empty* name (#1529) and called
// setVar on whatever else it was given, so `set --; printf "<%s>" ${@:=abc}`
// substituted `abc` at status 0 in every dialect where all six columns refuse
// fatally — the failure shape this codebase minds most, a plausible value
// where the shell stopped, and a later read of the parameter finds nothing
// behind the word that was substituted.
//
// Two things had to exist before it could be widened, and now do:
//
//   - Four wordings, since `${name:=word}` is in every dialect where
//     `${name::=word}` is in one. See Diagnostics.AssignThroughExpansionBadName.
//   - A positional axis. zsh assigns `${1:=abc}` and the other five refuse it,
//     which is not a wording swap — see
//     Semantics.AssignThroughExpansionMayNameAPositional. The unconditional
//     operator does not ask it: `${1::=new}` assigns in the one shell that can
//     write it, so there is no second answer to hold.
//
// dash's status is not a third thing. It exits 2 where the others exit 1,
// which is Semantics.FatalErrorStatusIsOne — the axis this failure already
// goes through, since it is fatalExpansion's.
//
// It is a run-time check and it fires only when the operator does:
// `set -- p; ${@:=abc}` is `p` at status 0 in all six and never reaches here,
// and `if false; then echo ${@:=abc}; fi` is silent in all six.
func (r *Runner) assignableTarget(op syntax.ParamOp, name string) bool {
	if op != syntax.ParamAssignAlways && isPositional(name) &&
		!r.ask(r.sem().AssignThroughExpansionMayNameAPositional,
			"`${1:=word}` assigning to a positional parameter") {
		if r.unspecified {
			// An axis no dialect answered, already reported where it was
			// asked. A refusal on top of it would be a second complaint
			// about one line, and the dialect's wording is the thing a run
			// with no dialect has not got.
			return false
		}
		// The one name the two operators part company over, and the one the
		// panel parts company over. Refused in the dialect's own words,
		// through the same door as every other unassignable name: what makes
		// a parameter unassignable does not change how the shell says so.
		return r.refuseAssignableName(name)
	}
	return r.assignableParamName(name)
}

func (r *Runner) assignableParamName(name string) bool {
	if r.isNameHere(name) || isPositional(name) {
		return true
	}
	return r.refuseAssignableName(name)
}

// refuseAssignableName ends the script over a parameter an assignment written
// inside an expansion cannot land on, and reports it the dialect's way.
//
// The second verb is the whole *word* the expansion stands in, which is
// ksh93's subject and nobody else's: measured, `x${@:=abc}y`, `"${@:=abc}"`
// and `a"${@}"b"${@:=abc}"c` are each blamed entire there. The name is the
// fallback for a refusal reached from something that is not a word — a `case`
// subject read another way, a caller of its own — where there is no word to
// print.
//
// Read here rather than through badSubstitutionSubject, which answers the
// same shape of question for a different sentence. The two coincide for
// ksh93 today; tying them together would make a change to either route a
// change to both, which is the reason this wording has a field of its own.
func (r *Runner) refuseAssignableName(name string) bool {
	written := name
	if w := syntax.PrintWord(r.expandingWord); w != "" {
		written = w
	}
	r.diagf("%s\n", Wording(r.diag().AssignThroughExpansionBadName,
		"not an identifier: %[1]s", name, written))
	// A word that could not be read rather than an expansion that failed,
	// which is the same line reportBadSubstitution draws and is measured on
	// the two routes that tell them apart. bash gives up the *line* and
	// carries on — `printf "<%s>" ${@:=abc}` on line 2 of a script still
	// prints `after` from line 3, at status 0 — and a failed expansion under
	// `-c` there exits 127 where this exits 1. Both come out right by
	// leaving the decision to failedExpansion, which reads
	// Semantics.FailedExpansionAbandonsTheLine; fatalExpansion ended the
	// shell in every dialect and took the 127 with it.
	r.expandErr = true
	return false
}

// assignSubscript is `${a[i]:=v}`, which assigns to the element rather than to
// the array.
//
// Only a numeric subscript: `${a[@]:=v}` is a question about the whole array
// that the panel does not answer alike, and guessing at it would be worse than
// leaving it alone.
//
// landed, where it holds a number, is the element the operator's test read,
// which the store goes to without evaluating the brackets again. See
// storeWhereTheReadLanded.
//
// afresh says the store reads the brackets again from their text, so a
// substitution in them runs a second time, after the word: measured
// 2026-12-25, `n=0; echo ${x[$(echo s$n >&2; echo 1)]:=$((n=5))}` writes
// `s0` and then `s5` in bash 5.3.20, bash 3.2.57 and zsh 5.9.3 (#7664).
func (r *Runner) assignSubscript(e *syntax.ParamExpr, v string, landed subscriptIndexRecord, afresh bool) {
	if afresh {
		defer r.armSubscriptSubstsAfresh(e.Subscript()).undo()
	}
	if e.IndexFlags != nil {
		// A flag group names the element, exactly as it does on the left of
		// an ordinary assignment: `${b[(r)y]:=V}` writes where the search
		// found, and `${b[(i)nomatch]:=V}` one past the last. The subscript
		// behind the group is a *pattern* rather than an expression, so the
		// arithmetic reading below cannot be reached with it.
		n, ok := r.flaggedAssignIndex(&syntax.Assign{
			Name: e.Name, Index: e.Subscript(), IndexFlags: e.IndexFlags,
		})
		if !ok {
			return
		}
		r.setArrayElem(e.Name, n,
			subscriptSubject(e.IndexText, r.subscriptAsWritten(e.Subscript())), v)
		return
	}
	idx := r.subscriptText(e.Subscript())
	if wholeArraySubscript(idx) {
		if !r.assocDeclared(e.Name) {
			r.storeThroughTheWholeArray(e, idx, v)
			return
		}
		r.storeThroughTheWholeTable(e, idx, v)
		return
	}
	if r.assocDeclared(e.Name) {
		r.setAssocElem(e.Name, idx, v)
		return
	}
	n, ok := landed.n, landed.ok
	if !ok {
		n, ok = r.subscriptIndex(idx)
	}
	if !ok {
		return
	}
	if r.expansionStoreAtTheBaseIsAScalarStore(n) {
		r.storeThroughExpansion(e.Name, v)
		return
	}
	r.setArrayElem(e.Name, n, subscriptSubject(e.IndexText, idx), v)
}

// storeThroughTheWholeTable is `${m[@]:=v}` firing on a name declared a
// table: a key named for the spelling in one dialect, a refused slice in
// another, the first key in a third. See
// Semantics.ExpansionStoreToTheWholeTable.
func (r *Runner) storeThroughTheWholeTable(e *syntax.ParamExpr, idx, v string) {
	switch r.sem().ExpansionStoreToTheWholeTable {
	case ExpansionStoreToTheWholeTableIsAnOrdinaryKey:
		r.setAssocElem(e.Name, idx, v)
		return
	case ExpansionStoreToTheWholeTableIsASlice:
		r.fatal("%s\n", Wording(r.diag().SliceOfAnAssociativeArray,
			"%[1]s: attempt to set slice of associative array", e.Name))
		return
	case ExpansionStoreToTheWholeTableWritesTheFirstKey:
		if a, ok := r.assocsLookup(e.Name); ok && len(a) > 0 {
			r.setAssocElem(e.Name, r.assocKeys(e.Name, a)[0], v)
			return
		}
		// A table with no key to write is where that column spins rather
		// than answering, so there is nothing to follow and it is refused
		// as the unanswered question it is.
	}
	r.diagf("%s\n", r.unanswered("what `${m[@]:=word}` stores over a table"))
	r.status, r.unspecified = 2, true
}

// storeThroughTheWholeArray is `${a[@]:=v}` firing on a name that is not an
// associative array: refused as a bad subscript in one dialect, and stored at
// the base in the others. See Semantics.ExpansionStoreToTheWholeArrayIsRefused.
func (r *Runner) storeThroughTheWholeArray(e *syntax.ParamExpr, idx, v string) {
	if r.ask(r.sem().ExpansionStoreToTheWholeArrayIsRefused,
		"`${a[@]:=word}` refused as a bad subscript") {
		r.failedSubscript("%s\n", Wording(r.diag().BadArraySubscript,
			"%[1]s[%[2]s]: bad array subscript", e.Name, idx))
		return
	}
	if r.unspecified {
		return
	}
	base := r.arrayBase()
	if r.expansionStoreAtTheBaseIsAScalarStore(base) {
		r.storeThroughExpansion(e.Name, v)
		return
	}
	r.setArrayElem(e.Name, base, subscriptSubject(e.IndexText, idx), v)
}

// expansionStoreAtTheBaseIsAScalarStore reports whether `${a[n]=v}` stores
// the whole name as a scalar rather than writing the element, which it does
// when n is the array's base. Over an array that holds an element, or held
// one once, the scalar store itself writes the element and leaves the name
// an array, so that case needs no test here: see scalarOverCompound and
// Semantics.ExpansionStoreAtTheBaseOfNoArrayIsAScalarStore.
func (r *Runner) expansionStoreAtTheBaseIsAScalarStore(n int) bool {
	return n == r.arrayBase() && r.sem().ExpansionStoreAtTheBaseOfNoArrayIsAScalarStore == Yes
}

// wholeArraySubscript reports whether a subscript names the whole array rather
// than one element, which is what decides whether `:` slices a list or takes a
// substring of a single value.
// listShapedOp reports whether the array path answers this operator with the
// *elements* when the subject is the whole array — one output per element,
// or a selection among them — rather than with one joined value.
//
// Named rather than written inline because two callers must agree on it: the
// array branch, which uses it to decide whether `${a[@]…}` keeps its fields,
// and bareArrayAsList, which uses it to decide whether rewriting a bare name
// to that subscript would reach the branch at all.
//
// The rewrite is local to expandAt — a node the branch declines is answered
// from the untouched original — so a second, drifting copy of this list would
// not produce a wrong *value*. It would produce a wrong *question*: the axis
// would be asked for an expansion whose answer is then thrown away, and an
// unanswered axis is a diagnostic rather than a shrug, so a core that has
// chosen no shell would refuse `a=(x y); echo ${a:=d}` over a reading it
// never used. Mutation says so — dropping the test here refuses all three of
// `${a:=d}`, `${a:?e}` and `${a=d}`.
//
// ParamNone is not here: the branch takes it under *any* subscript, because
// `${a[0]}` is one element and still comes from this path.
func (r *Runner) listShapedOp(e *syntax.ParamExpr) bool {
	return e.Op == syntax.ParamSubstring || e.Op == syntax.ParamTransform ||
		reshapesElements(e.Op) || zipsElements(e.Op) || elementOp(e.Op) ||
		r.yieldsTheArray(e)
}

// listBase is the values an expansion stands for where it stands for several
// of them, and whether it does.
//
// Two sources reach it and the pipeline above cannot tell them apart, which
// is the point. A subscript on a *name* supplies elements; a nested
// expansion whose inner came to a list supplies fields. Everything the
// pipeline then does — the slice, the element filter, the per-element
// operators, the `[*]` join, the glob-escaping and the splitting — is the
// same question for both, and asking it in one place is what keeps the
// nested spelling from acquiring a second, thinner answer of its own. The
// nested half arrived with none at all: it was refused by name, and the one
// shape that slipped past the refusal — an inner that lost its elements
// before it was counted — was joined into a single plausible field at status
// 0 (#1509).
//
// The operator guard is the array's alone. A nested list takes every
// operator elementwise in the shell with the grammar — measured,
// `${${a[@]}#x}`, `${${a[@]}:1}`, `${${a[@]}:#y}` and `${${a[@]}//y/Q}` all
// distribute — where a subscript naming one element must not: `${a[0]:1}` is
// a substring of that element and slicing the list there would drop it.
//
// *Which* subscripts name several is subscriptYieldsAList's question, asked
// here rather than re-derived. This spelled out `[@]` and a search inline,
// which is that predicate with its range clause struck off, so an operator
// over a range ran on one word made of the elements: measured on
// `a=(xa xb xc)`, `set -- ${a[1,3]#x}` leaves three parameters and
// `set -- ${a[1,3]:#xb}` two, where this reading left one apiece. The
// quoted spellings hid it, because a quoted range joins anyway.
func (r *Runner) listBase(e *syntax.ParamExpr) ([]string, bool) {
	if e.Length {
		// `${#…}` is a number, and which number it is — the element count or
		// the length of a string — is answered where the length is taken.
		return nil, false
	}
	if e.Inner != nil {
		words, _, isList := r.nestedWords(e)
		if !isList {
			// Not a list, so the scalar path answers it — and that path
			// expands the inner too. nestedWords has already put the fields
			// back in the hold for it: `${${v}#a}` with a command
			// substitution inside runs it once, and asking twice ran it
			// twice. See holdNested.
			return nil, false
		}
		if !r.nestedListIsWhatItCameTo(e) {
			return nil, false
		}
		return words, true
	}
	if e.Index == nil {
		return nil, false
	}
	if r.wholeSubscriptSlicesAScalar(e) {
		// `${s[@]:1}` on a name holding one string is a slice of that
		// *string*, not of a list of one — so the scalar path answers it,
		// and the offsets count characters there exactly as they do for
		// `${s:1}`. Taking it here counted elements instead: an offset
		// inside the value answered with the whole of it and an offset of 1
		// dropped the only element and answered nothing, both at status 0
		// (#1850).
		return nil, false
	}
	switch {
	case e.Op == syntax.ParamNone:
	case r.listShapedOp(e) && r.subscriptYieldsAList(e):
	default:
		return nil, false
	}
	return r.arraySubscript(e)
}

// nestedListIsWhatItCameTo reports whether a nested expansion whose inner
// came to a list yields that list. A `+` never does: it is its word when the
// test does not fire and nothing when it does.
//
// The other operators distribute over the list and the list is their input.
// A `+` with a written word reaches substitutedWordFields before this; a `+`
// with nothing behind it does not — the parser builds no operand word — and
// arrived here, where the list came back as though no operator had been
// written. Measured 2026-10-04 on zsh 5.9.2 under -f, with `a=(x y)` and
// `y=1`:
//
//	${$((7))+}  ${$(echo 7)+}  ${$((7)):+}  ${${a}+}  ${${a}:+}   nothing
//	"${${a[@]}+}"                          one empty field
//	${${y}+}  "${$((7))+}"                 nothing, and these were right:
//	                                       a scalar inner is not a list
//	${$((7))-}  ${${a}-}                   7, and x y: the list, unchanged
//
// The arithmetic and command substitutions are lists here because unquoted
// they always are (see nestedInnerIsAList), and a replacement word is read
// unquoted — which is why powerlevel10k's `Dev${$((_p9k__d+=6))+}` drew the
// count into every shortened directory (#5866). The scalar path answers the
// `+`, as it already did for a scalar inner.
//
// `-`, `=` and `?` need no answer here. On the side where they substitute
// their word, a written word went to substitutedWordFields, and an absent one
// fires only on a list that came to nothing, where the list and the empty
// word are the same answer.
func (r *Runner) nestedListIsWhatItCameTo(e *syntax.ParamExpr) bool {
	return e.Op != syntax.ParamAlternate
}

// positionalsAsList gives `$@` and `$*` under an operator the subscript that
// makes the array path answer them, and reports whether it did.
//
// The operators that take a whole array elementwise take the *positional
// parameters* the same way, and that is unanimous rather than a dialect's
// reading: on `set -- ax bx cx`, `${@#a}` is `x bx cx` as three fields in
// bash 5.3, bash 3.2, dash, ksh93 and zsh alike, and so are `${*#a}`,
// `${@//x/Y}` and `${@:-d}`. Without this the node fell through to the
// scalar path, where `$@` is the parameters *joined*, so every one of those
// came back as a single field with the operator applied once to the join —
// `${@#a}` as `x bx cx` in one word, at status 0. Nothing distinguishes the
// two readings by field count when the operator happens to be a no-op on the
// join, which is why `${@%x}` looked right (`ax bx c`, matching dash) while
// `${@#a}` was wrong in the same run.
//
// A rewrite for the same reason bareArrayAsList is one: `${@[@]#a}` already
// answers this correctly, through the branch that distributes an operator
// over the elements, asks the `[*]` join axis where the readings differ, and
// glob-escapes each field. Giving the bare spelling that node is what keeps
// the two from drifting, rather than growing a second, thinner copy of the
// same pipeline beside it.
//
// The subscript is the name's own: `@` takes `[@]` and `*` takes `[*]`, which
// is what preserves the difference between them — measured, `"${*#a}"` is one
// joined field where `"${@#a}"` is three, exactly as `"${a[*]}"` and
// `"${a[@]}"` differ. Quoting is not consulted here at all, because the array
// path below already reads it off the span.
//
// Two operators stay off this path deliberately:
//
//   - ParamNone, which the `$@` and `$*` branches further down already
//     answer, quoting, escaping and all.
//   - ParamTransform, which has its own measured branch below for exactly
//     these two names.
//
// ParamSubstring is on this path too, and getting it here took one extra
// step. The offset does not count the same thing it counts for a named array:
// `${@:1}` is all three parameters on a list of three — measured in bash 5.3,
// ksh93 and zsh 5.9.2 — where `${a[@]:1}` drops the first element. The reason
// is not that the positional slice is 1-based; it is that the positional list
// has one more element at the front. `$0` is element 0, so `${@:0}` is the
// shell's own name followed by every parameter and `${@:1}` is `$1` onward,
// both of which fall straight out of counting from 0 over `$0 $1 … $n`. See
// positionalSliceElems, which is where that element is put on.
//
// So the subscripted spelling agrees rather than differing: `${@[@]:1:2}` is
// `$1 $2` in zsh, not the array reading that drops one, and it is the same
// list being counted (#1589).
func (r *Runner) positionalsAsList(e *syntax.ParamExpr) (*syntax.ParamExpr, bool) {
	if e.Name != "@" && e.Name != "*" {
		return nil, false
	}
	// The same shapes bareArrayAsList declines, and for the same reasons: a
	// subscript is already the question this answers, and the length, the
	// indirection and the `${!prefix@}` prefix are all read before an
	// operator is.
	if e.Index != nil || e.Length || e.Indirect || e.Prefix != 0 {
		return nil, false
	}
	switch e.Op {
	case syntax.ParamNone, syntax.ParamTransform:
		return nil, false
	}
	if !r.listShapedOp(e) {
		// An operator the array branch answers with one joined value is
		// already right on the scalar path, and rewriting the node would ask
		// the array axes for an answer nothing then uses.
		return nil, false
	}
	listed := *e
	listed.Index = &syntax.Word{Spans: []syntax.Span{{Kind: syntax.Literal, Value: e.Name}}}
	switch e.Op {
	case syntax.ParamDefault, syntax.ParamAssign, syntax.ParamError:
		if r.sem().OperatorDistributesOverTheFieldList == No {
			// The dialects that join the list before an operator answer
			// from the joined string, which is one field however empty.
			break
		}
		// The test was taken on the parameter itself and did not fire, so
		// what this stands for is the list as it is. Asked again of the
		// rewritten node, the test would read an array with no elements —
		// unset — where the dialect calls `$@` with none set, and substitute
		// the word: `set --; set -- "${@-w}"` left one field in zsh 5.9.2's
		// column where the shell leaves none.
		listed.Op, listed.Arg, listed.Colon = syntax.ParamNone, nil, false
	}
	return &listed, true
}

// bareArrayAsList gives a bare array name the `[@]` subscript one dialect
// reads it with, and reports whether it did.
//
// `$a` is the elements there — one field each, a slice slicing the *list* and
// `:#` filtering it — exactly as `${a[@]}` is, where bash and ksh93 read the
// bare name as one element and dash has no arrays to ask about. Answering it
// by rewriting the node is what keeps the two spellings from drifting:
// everything `${a[@]}` already gets right, `$a` gets right for the same
// reason and by the same code, and a later fix to one is a fix to both.
//
// Only where the reading can be seen, which is three conditions:
//
//   - Unquoted. Quoted, both readings are one field holding the joined value
//     — that is ArrayScalarIsTheWholeArray's question and it is already
//     answered — so `"$a"` must stay on the scalar path.
//   - In a context that splits. Measured, an unquoted bare name in a context
//     that does not split is the joined value in zsh too: `IFS=-; v=$a` is
//     `x-y-z`, and so are `[[ $a = x-y-z ]]`, `case $a`, and a here-document
//     body. splitNever is exactly those contexts.
//   - More than one element, or an operator whose answer depends on the
//     subject being a list even at one. A one-element array is that element
//     under either reading and every value-to-value operator agrees on it;
//     `${a:1}` and the element-selecting three do not, because a slice takes
//     elements where a substring takes characters and a filter can drop the
//     only element there is. An empty array is no field under either reading,
//     unless the expansion is distributive, where it is the one shape that
//     tells an empty array from a name that is not one — see the count below.
//
// Every one of those is a guard on the *question*, not on the answer: the
// rewrite is local to expandAt, so a node it declines is answered from the
// untouched original either way. What asking too widely costs is the core —
// an unanswered axis is a diagnostic, so a question asked where the readings
// agree turns `a=(x); echo $a` into a refusal.
func (r *Runner) bareArrayAsList(e *syntax.ParamExpr, s syntax.Span, sp splitPolicy) (*syntax.ParamExpr, bool) {
	// A subscript is already the question this answers. `${#a}` is
	// ArrayLengthWithoutSubscriptIsCount's, and asking this one as well
	// refuses it on a core that has chosen no shell — measured by mutation.
	// The indirection and the prefix are here for a reading rather than for a
	// question: `${!a}` reads the value as a *name*, and the same node
	// subscripted is the array's *subscripts*, which the branch below would
	// duly answer with. No grammar reaches that pairing today — the two that
	// spell `${!…}` at all answer this axis no — so no test can tell the
	// guard from its absence, and it stays because the reading it prevents is
	// a different construct rather than a different field count.
	//
	// A flag group needs no clause: expandFlagged answers every node carrying
	// one and returns before this is reached.
	if e.Index != nil || e.Length || e.Indirect || e.Prefix != 0 {
		return nil, false
	}
	// The subscript the name is read with depends on the quoting, because the
	// two spellings of the list do: unquoted it is `[@]`, one field per
	// element, and quoted it is `[*]`, one field holding their join. That is
	// the same division `${a[@]}` and `${a[*]}` already keep, and giving the
	// bare name both halves is what stops the two from drifting.
	sub := "@"
	switch {
	case zipsElements(e.Op):
		// The elements either way, because the zip's own answer is a list
		// whatever the quoting: `"${a:^b}"` is two fields. What quoting
		// decides is that the *left* operand arrives as one word, and the
		// zip does that itself — taking `[*]` here would join the result
		// instead, which is the wrong end (#2112).
		if s.Quoting != syntax.Unquoted && r.sem().ArrayScalarIsTheWholeArray != Yes {
			return nil, false
		}
	case s.Quoting == syntax.Unquoted:
		// With no operator, and in a context that keeps no fields, the two
		// readings coincide and the scalar path already answers: measured,
		// `IFS=-; v=$a` is `x-y-z` in the shell with the reading too. With
		// one, they do not, and the operator runs over the *elements* with
		// the join happening after it — which is the whole of #2326:
		//
		//	y=(ab ab); x=${y#ab}      zsh ` `, and this shell ` ab`
		//	z=(x y);   x=${z:/x/Q}    zsh `Q y`, and this shell `x y`
		//
		// The quoted spelling is the control and the two are each other's:
		// `x="${y#ab}"` is ` ab` in zsh as well, because there the join at
		// rule 5 runs first and the trim takes one `ab` off the pair it
		// made. This shell gave the quoted answer to both.
		//
		// The flag-group path has answered it this way since #2290 —
		// `x=${(j:+:)y#ab}` is `+` on both sides — and this is the same
		// rule reached by a word with no flag group in it, so the two must
		// not be able to disagree.
		if sp == splitNever && e.Op == syntax.ParamNone {
			return nil, false
		}
		if e.Op != syntax.ParamNone && !r.listShapedOp(e) && sp != splitNever {
			return nil, false
		}
	case opReadsTheList(e.Op):
		// Quoted, only the slice needs this. Every other operator is already
		// right through the scalar path: the quoted value *is* the elements
		// joined, and an operator applied to that one string is exactly the
		// "quotes join first" reading the shell follows — measured on the
		// trims, the replacements, `:-` and the three element-selecting
		// operators, all of which already agree. The slice is the one that
		// does not, because its offset counts *elements* under `[*]` where it
		// counts characters in a string: `a=(one two three); "${a:1}"` is
		// `two three` where the name is the list and `ne` where it is the
		// joined value, and on a one-element array it is nothing at all
		// against `olo`. opReadsTheList is that predicate, already named for
		// the unquoted side of the same question.
		sub = "*"
		// Read rather than asked. This is not a new question — it is
		// ArrayScalarIsTheWholeArray, which the scalar path below asks and
		// diagnoses for exactly this node. Asking it here as well would
		// print the refusal twice on a core that has chosen no shell, so a
		// No or an unanswered axis simply declines and lets the one place
		// that already owns the question do the talking.
		if r.sem().ArrayScalarIsTheWholeArray != Yes {
			return nil, false
		}
	default:
		return nil, false
	}
	// arrayElementCount reports zero for a name that is not an array at all,
	// and says which of the two the zero is. Ordinarily the count is the
	// whole test — a scalar and an empty array both stop here, and neither
	// has a reading the two answers differ on — and a distributive expansion
	// is the exception, because it is the one reading under which an empty
	// list is not the same as an empty value. Measured: `a=(); x${^a}y` is
	// no word at all, where `x${^u}y` on a name that was never an array is
	// the single word `xy`. The list path is what can say "no fields"; the
	// scalar path below has only the empty string to say it with.
	n, isArray := r.arrayElementCount(e.Name)
	switch {
	case zipsElements(e.Op):
		// A zip takes whatever the name holds, including nothing and
		// including a scalar: measured, `s=one; b=(x y); ${s:^b}` is
		// `one x`, so a scalar is the one-element list it already is, and
		// an empty array is no elements unquoted and one empty word quoted.
		// Neither reading is available from the scalar path, which has one
		// string to answer with.
		//
		// A name holding *nothing at all* is the exception and is the
		// scalar path's: measured, `a=(); "${a:^b}"` is the two fields ``
		// and `x` where `unset a; "${a:^b}"` is no field. Set-and-empty is
		// one empty word; never-set is not a word.
		if _, held := r.arrayElems(e.Name); !held {
			return nil, false
		}
	case n == 0:
		// A distributive expansion is one caller that can say "no fields";
		// an inner expansion and a count are the others, and they were
		// missing. Measured on zsh 5.9.2, `u=()`: `${#${u}[@]}` is `0` and
		// `${#${u}}` is `0`, where a scalar path with one empty string to
		// answer with counts 1 (#2326). Runner.expandingNestedInner is the
		// flag both of those set — see countingElements — and it is the
		// same reason it exempts an empty element from being dropped.
		//
		// And a slice of a name that counts from `$0` is never empty: `set
		// --; "${argv:0}"` is `$0` (#7871).
		sliced := e.Op == syntax.ParamSubstring && r.slicesThePositionals(e)
		if !isArray || (!r.rcExpandOn(s) && !r.expandingNestedInner && !sliced) {
			return nil, false
		}
	case n == 1 && !opReadsTheList(e.Op):
		return nil, false
	}
	// Only the unquoted spelling asks this. The quoted one is
	// ArrayScalarIsTheWholeArray's question and the branch above has already
	// read it — asking the field-count axis as well would demand two answers
	// for one reading, and on a core that has chosen no shell it refused
	// `"${a:1}"` over an axis whose answer it never used.
	if sub == "@" && !r.ask(r.sem().ArrayNameWithoutSubscriptIsTheList,
		"a bare array name being its elements") {
		return nil, false
	}
	listed := *e
	listed.Index = &syntax.Word{Spans: []syntax.Span{{Kind: syntax.Literal, Value: sub}}}
	return &listed, true
}

// opReadsTheList reports whether an operator still tells the two readings
// apart when the array holds exactly one element.
//
// The slice alone does: `a=(abcdef); ${a:1}` is nothing at all where the name
// is the list — one element with the first dropped — and `bcdef` where it is
// that element's characters. The offset counts elements in one reading and
// characters in the other, and one element is enough for those to diverge.
//
// The three element-selecting operators look like they belong here and do
// not, which mutation is what settled: `${a:#p}` on a one-element list keeps
// that element or drops it, and on the scalar it is the same element tested
// against the same pattern, so the two readings coincide — and `:|` and `:*`
// coincide for the same reason. Every other operator maps a value to a value
// and gives the same answer whichever way the single element was reached.
func opReadsTheList(op syntax.ParamOp) bool {
	// The zip joins with the slice rather than with the other operators: a
	// quoted `"${a:^b}"` is still two fields, so the scalar path's one string
	// cannot answer it. What quoting decides here is only that the *left*
	// operand arrives as one word, which is why `"${a:^b}"` on `(1 2 3)` and
	// `(x y z)` is `1 2 3` and `x` (#2112).
	return op == syntax.ParamSubstring || zipsElements(op)
}

func wholeArraySubscript(idx string) bool { return idx == "@" || idx == "*" }

// wholeArrayIndex is the same question asked of a node, which is where a flag
// group can be seen.
//
// A group takes the two whole-array spellings away: measured,
// `${a[()@]}` and `${a[(e)*]}` are `bad math expression: operand expected`
// in the grammar that has groups, where `${a[@]}` is the array. So `@` and
// `*` are the whole array only in a subscript nothing opened, and every
// reading that asks has to ask about the node rather than about the text —
// asking about the text is how `${a[(r)@]}` came to be shaped like a list
// while answering with one element.
// A **quoted** `@` takes them away as well, and that is measured rather than
// reasoned: `${n["@"]}` on an associative array looks up a key and finds
// nothing in bash, ksh93 and zsh alike, and on an indexed one it is an
// arithmetic error in all three, because `@` is no number. So the two
// spellings are read off the subscript *as written* — searchOperand's text,
// with substitutions performed and quotes kept — and never off the key quote
// removal produced, which is `@` under one of the two readings the axis
// offers and would make the whole array of a lookup.
func (r *Runner) wholeArrayIndex(e *syntax.ParamExpr) bool {
	_, ok := r.wholeArraySubscriptAsTyped(e)
	return ok
}

// joinedArrayIndex is `[*]`, the spelling that joins, asked the same way.
func (r *Runner) joinedArrayIndex(e *syntax.ParamExpr) bool {
	sub, ok := r.wholeArraySubscriptAsTyped(e)
	return ok && sub == "*"
}

// atArrayIndex is `[@]`, the spelling that keeps its fields, asked the same
// way.
func (r *Runner) atArrayIndex(e *syntax.ParamExpr) bool {
	sub, ok := r.wholeArraySubscriptAsTyped(e)
	return ok && sub == "@"
}

// wholeArraySubscriptAsTyped is the whole of the reading the three predicates
// above share: which of the two spellings a subscript is, and whether it is
// one at all.
//
// **The characters have to be typed.** A subscript that merely *comes out* `@`
// is an expression like any other, and the store has said so since #3878 —
// Runner.assignWholeArraySubscript reads `Assign.IndexText`, the text before
// any expansion, because `i=@; a[$i]=Z` is `bad math expression: operand
// expected at '@'` in the column that takes the typed spelling. The read was
// still asking what the subscript *expanded to* and answered the whole array
// for every way of arriving at those characters. Measured 2026-09-20 on bash
// 5.3.20 and ksh93u+, script files under `env -i PATH=/usr/bin:/bin` with a
// scratch HOME, `a=(p q r); K=@` in front of each:
//
//	${a[$K]}         arithmetic syntax error in both — was `p q r` at 0
//	${a[${K}]}       likewise — was `p q r`
//	${a[$(echo @)]}  likewise — was `p q r`
//	${a[ @ ]}        likewise, the blanks alone are enough — was `p q r`
//	${a[@]}          the array. The control, and the only spelling there is
//	${a["@"]}        the refusal, in both — already right, the other control
//
// and over a table, `typeset -A m=([k]=v); m[@]=Z` — the key both columns
// store there — `${m[$K]}` is the *key's* value `Z` in both, where this shell
// joined every value and answered `Z v`. So neither column reads an expanded
// `@` as a whole-array spelling, and each spells out which ordinary reading it
// falls back to: a key on a table, an expression on an array (#3889).
//
// One unquoted literal span and nothing else, which is that rule stated
// positively. Quoting was already taken away and stays so — `${a["@"]}` and
// `${a['@']}` are arithmetic refusals in both columns — and the blanks are
// the row that says a trim cannot stand in for this: `subscriptAsWritten`
// trimmed them on the reasoning that "a whole-array spelling never has them
// anyway", and the panel's answer to `${a[ @ ]}` is that a spelling with
// blanks in it is not one.
//
// A flag group takes both spellings away as well, which is the older half of
// this predicate: `${a[()@]}` and `${a[(e)*]}` are `bad math expression:
// operand expected` in the grammar that has groups.
func (r *Runner) wholeArraySubscriptAsTyped(e *syntax.ParamExpr) (string, bool) {
	if e == nil || e.IndexFlags != nil {
		return "", false
	}
	w := e.Subscript()
	if w == nil || len(w.Spans) != 1 {
		return "", false
	}
	s := w.Spans[0]
	if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted ||
		!wholeArraySubscript(s.Value) {
		return "", false
	}
	return s.Value, true
}

// subscriptAsWritten is the subscript's text with its substitutions performed
// and nothing else touched, trimmed of the blanks a whole-array spelling never
// has anyway. It is searchOperand under a name that says what the
// whole-array readings want of it.
func (r *Runner) subscriptAsWritten(w *syntax.Word) string {
	return strings.TrimSpace(r.searchOperand(w))
}

// elementOp reports the operators that apply to each element when the
// subscript names the whole array: the trims, the replacements, and the case
// changes. `${a[@]#p}` trims every element — unanimous in the three shells
// with arrays, and applying it to the first alone was the silent bug this
// names: `${a[@]#a}` on `(aa ab)` came back `a ab` with status 0.
func elementOp(op syntax.ParamOp) bool {
	switch op {
	case syntax.ParamTrimPrefix, syntax.ParamTrimPrefixLong,
		syntax.ParamTrimSuffix, syntax.ParamTrimSuffixLong,
		syntax.ParamReplace,
		syntax.ParamUpper, syntax.ParamLower, syntax.ParamToggle,
		syntax.ParamUpperFirst, syntax.ParamLowerFirst, syntax.ParamToggleFirst:
		return true
	}
	return false
}

// listBoundary is what the fields of `$@` are strung together with in the
// dialect that runs an operator over the list once instead of over each
// element.
//
// A byte rather than a separator anyone chose: it has to be one that cannot
// be in a word and cannot be matched by a literal in the pattern, because
// what a script sees is that the pattern does not reach across a field.
// Measured 2026-09-16, `set -- ab cd; printf "[%s]" "${@#ab c}"` is `[ab][cd]`
// in dash and BusyBox ash — the pattern `ab c` is a prefix of the fields
// written out with a space between them and matches nothing here, so the
// boundary is not a space. `IFS=:` does not move the answer either, so it is
// not the field separator. A `*` does cross it: `"${@##a*}"` over
// `aa ab ba` is one empty field in both, so the boundary goes when the
// pattern takes everything.
const listBoundary = "\x00"

// joinsTheListBeforeAnOperator runs a trim or a replacement over `$@` as one
// string rather than over each field, and reports whether it did.
//
// dash and BusyBox ash do, and it is visible whenever a second field also
// matches: `set -- aa ab ba; printf "[%s]" "${@#a}"` is `[a][b][ba]` in bash,
// zsh and ksh93 — each field trimmed — and `[a][ab][ba]` in dash and ash,
// where the leading `a` comes off the joined string once and what is left is
// split back into the fields it was made of. Measured 2026-09-16 on Apple's
// dash-16, Debian's and Alpine's dash 0.5.12 and BusyBox ash 1.37.0.
//
// It matters to a script that trims a prefix off its own arguments —
// `set -- "${@#--}"` — which reaches every argument in three shells and only
// the first here.
//
// Asked only where the two readings differ, which is the rule the `[*]` axis
// beside it follows: `set -- aa ab; "${@%b}"` is `aa a` either way and needs
// no answer.
//
// **An empty list is asked too**, and that is a correction. This used to skip
// one on the reasoning that joining nothing and splitting it back would turn
// no fields into one empty field — which is exactly what the two shells that
// join do. Measured 2026-09-18, `set --; n "${@#o}"` is `1:<>` in dash 0.5.12
// and in BusyBox ash 1.37.0 and `0:<>` in bash 5.3.20, zsh 5.9.2 and ksh93u+,
// with the replacement and the global replacement answering the same way and
// `n "$@"` with no operator answering `0:<>` everywhere. So the field the join
// makes is the measurement rather than an artifact of it, and the control one
// row down is what says the operator is what produces it (#3413).
func (r *Runner) joinsTheListBeforeAnOperator(e *syntax.ParamExpr, elems, mapped []string,
	apply func(string) string,
) ([]string, bool) {
	if !r.keepsFieldsUnderAnOperator(e) {
		return nil, false
	}
	if r.sem().OperatorDistributesOverTheFieldList == Yes {
		// A dialect that has answered already gets no trial run of the
		// joined reading: the operator's words are expanded by that run, so
		// a substitution or an arithmetic side effect in the replacement
		// would fire for a reading that is then thrown away. Measured
		// 2026-10-02 on zsh 5.9.2, `i=0; c=(ab cd); x=(${c[@]/b/$((++i))})`
		// leaves i at 1 — which is zi's scheduler, whose replacement calls
		// a math function that appends to a queue (#5394).
		return nil, false
	}
	joined := strings.Split(apply(strings.Join(elems, listBoundary)), listBoundary)
	cut := replacementCut(e, elems, joined)
	if slices.Equal(joined, mapped) && cut < 0 {
		return nil, false
	}
	if r.ask(r.sem().OperatorDistributesOverTheFieldList,
		"an operator on `$@` applying to each field") {
		return nil, false
	}
	if cut >= 0 && r.ask(r.sem().ReplacementEndsTheJoinedFieldList,
		"a replacement ending `$@` at the field it replaced in") {
		return joined[:cut], true
	}
	return joined, true
}

// replacementCut is where a joined field list ends when a **non-global**
// replacement is what the dialect cuts it at, or -1 when there is nothing to
// cut: the length the list keeps, counting the field the replacement landed
// in.
//
// One shell in the panel cuts, and it is the shape a script cannot see coming:
// measured 2026-09-18 in the digest-pinned Alpine image with `cmd/ash`
// cross-compiled into the same container, `set -- xb alpha beta; n "${@/a/-}"`
// is `2:<xb><-lpha>` in BusyBox ash 1.37.0 — the parameters before the match
// are kept, the one holding it is replaced, and every parameter after it is
// gone — against `3:<xb><-lpha><beta>` from the join reading alone and
// `3:<xb><-lpha><bet->` from bash 5.3.20, zsh 5.9.2 and ksh93u+, which replace
// in every parameter. See Semantics.ReplacementEndsTheJoinedFieldList, where
// the three controls are.
//
// Computed without asking anything, because it is also what tells the caller
// the two *distribute* readings differ in outcome: they can produce the same
// fields — `set -- 'p q' r; "${@/q/-}"` is `p -` and `r` either way — and
// still part over how many of those fields survive.
//
// -1 where no field but the last changed, so a replacement in the final
// parameter and a pattern that matched nothing never reach an axis.
func replacementCut(e *syntax.ParamExpr, elems, joined []string) int {
	if e.Op != syntax.ParamReplace || e.All {
		return -1
	}
	for i := range joined {
		if i < len(elems) && joined[i] == elems[i] {
			continue
		}
		if i+1 >= len(joined) {
			return -1
		}
		return i + 1
	}
	return -1
}

// keepsFieldsUnderAnOperator is the shape the axis above is about: the one
// that stays several fields in quotes, which is `$@` and every spelling of it.
//
// `[*]` is the other side of the same line and has an axis of its own a few
// lines up, asked with the separator a script chose rather than with a
// boundary nothing can match — a join a script can see the seam of is a
// different question from one it cannot.
func (r *Runner) keepsFieldsUnderAnOperator(e *syntax.ParamExpr) bool {
	return !r.subscriptJoinsElements(e)
}

// elementOpApplier expands the operator's words once and returns the operator
// as a function over one value.
//
// Once, not once per element: `${a[@]#$(cmd)}` runs the command a single time
// in every shell with arrays — measured — and re-expanding per element would
// also re-fire whatever side effects the word carries.
func (r *Runner) elementOpApplier(e *syntax.ParamExpr) func(string) string {
	switch e.Op {
	case syntax.ParamTrimPrefix, syntax.ParamTrimPrefixLong,
		syntax.ParamTrimSuffix, syntax.ParamTrimSuffixLong:
		pattern := r.patternOf(e.Arg)
		return func(v string) string { return r.trimWith(v, pattern, e) }
	case syntax.ParamReplace:
		pattern := r.patternOf(e.Arg)
		// The replacement too, once for the list, where the pattern reports
		// nothing that would change it from one element to the next — and the
		// pattern's options, where nothing can change them. See
		// replaceWithReading and listReplacement.
		held := new(listReplacement)
		return func(v string) string { return r.replaceWithReading(v, pattern, e, held) }
	default:
		pattern := r.patternOf(e.Arg)
		return func(v string) string { return r.changeCaseWith(v, pattern, e) }
	}
}

// arrayIndices is the subscripts of an array of n elements, as words.
//
// From 0, not from this dialect's array base. Both shells that have the form
// count from 0 — bash and ksh93 answer `0 1 2` — and zsh, the one that counts
// subscripts from 1, rejects `${!a[@]}` as a bad substitution before any of
// this runs. So a base here would be a guess about a dialect that never
// reaches it, and mutation duly showed no test could tell it from 0.
//
// Dense, because this shell's arrays are: `a=(x); a[5]=y` leaves six elements
// here where bash leaves two, so these are 0..n-1 rather than the subscripts
// that were actually assigned. That is the array model rather than this
// expansion, and it is the same gap `${#a[@]}` already has.
// subscriptsOf is what `${!a[@]}` yields: the subscripts of a stored array,
// or a plain count for anything else that reads as one.
func (r *Runner) subscriptsOf(name string, n int) []string {
	if a, ok := r.assocFor(name); ok {
		// An associative array's subscripts are its keys — in key order,
		// because the shells promise no order and sorted is the one this
		// implementation keeps everywhere.
		return r.assocKeys(name, a)
	}
	if a, ok := r.arraysLookup(name); ok {
		keys := r.arrayKeys(a)
		base := r.arrayBase()
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			// Positions are stored from zero and subscripts are written from
			// wherever the dialect counts, so the base goes back on here —
			// the same edge it came off at.
			out = append(out, itoa(k+base))
		}
		return out
	}
	// Not a stored array — a produced one, or a scalar read as an array of
	// one. Those have no subscripts of their own, so they are counted.
	return arrayIndices(n)
}

func arrayIndices(n int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, itoa(i))
	}
	return out
}

// sliceElems is `${a[@]:off:len}` — the same arithmetic substring does, over a
// list instead of a string.
//
// Measured unanimous in bash, ksh93 and zsh for every shape but one, including
// the offset being counted from 0 in zsh, whose *subscripts* count from 1.
//
// The exception is a negative length, where the three disagree: bash refuses
// it outright for a list (`substring expression < 0`) though it accepts it for
// a string, ksh93 yields nothing, and zsh reads it as an offset from the end.
// This follows the rule the string form here already uses, so the two spellings
// agree with each other, and lands on zsh's answer.
// positionalSliceElems puts `$0` on the front of the positional parameters, so
// that a slice counts over `$0 $1 … $n` and lands where every shell with the
// construct lands.
//
// Only for a slice, and only for the positional list. It is what makes
// `${@:1}` all of the parameters where `${a[@]:1}` drops the first element —
// one list is longer at the front, rather than one offset being 1-based. And
// it is why `${@:0}` names the shell: measured on `set -- ax bx cx`,
// `"${@:0}"` is four fields beginning with the shell's own path in bash 5.3
// and zsh 5.9.2 both, where `"${@:1}"` is three.
//
// No other operator wants it. `${@#a}` distributes over the parameters and
// `$0` is not one of them — measured, it is three fields on a list of three —
// so this stands at the slice and not where the elements are fetched.
//
// A negative offset needs no special case: `${@: -1}` is the last parameter
// either way, because the extra element is at the front and counting back from
// the end never reaches it.
func (r *Runner) positionalSliceElems(e *syntax.ParamExpr, elems []string) []string {
	if !r.slicesThePositionals(e) {
		return elems
	}
	// Through specialParam rather than r.Name, because `$0` is not always the
	// shell: one dialect answers with the function or sourced file it is
	// inside (Semantics.DollarZeroNames), and a slice that
	// reached past its own `$0` for a different answer than `$0` gives would
	// be two readings of one parameter.
	zero, _ := r.specialParam(&syntax.ParamExpr{Name: "0"})
	return append([]string{zero}, elems...)
}

// slicesThePositionals reports whether a slice of e counts over the
// positional list with `$0` on its front: `@` and `*`, and a produced array a
// dialect has registered as the same list under another name
// (SetDynamicArraySlicedFromZero).
//
// **The parameter decides**, and nothing else the expansion carries. Measured
// 2026-12-27 on zsh 5.9.3 with `set -- p q r` and `X` as `$0`, five runs per
// row: `"${@:1}"`, `"${(@)@:1}"`, `"${(U)*:1}"`, `"${argv:1}"` and
// `"${argv[@]:1}"` are all three words beginning `p`, and the same five at
// offset 0 all begin with `X` — while `a=(p q r)` with `"${(@)a:1}"` is `q r`.
// A flag, a subscript of the whole list, and the substitution being nested
// inside another (`${#${(@)@:1}}` is 3) change none of it (#7871).
func (r *Runner) slicesThePositionals(e *syntax.ParamExpr) bool {
	return e.Name == "@" || e.Name == "*" || r.dynamicArraySlicedFromZero[e.Name]
}

// positionalSliceBound restates the bound a refused positional slice names,
// in the numbers the shell that names them counts in.
//
// positionalSliceElems above puts `$0` on the front of the list, so the slice
// this engine performs is over one more element than the parameters. The
// shell that quotes the computed end and start back does **not** count that
// element — except at offset 0, where `$0` is in the slice and it does.
// Measured 2026-09-27 on zsh 5.9.2, `${@:off:-9}` on six parameters:
//
//	off  0   substring expression: -2 < 0     7 - 9, and the start as written
//	off  1   substring expression: -3 < 0     6 - 9, and the start one back
//	off  2   substring expression: -3 < 1
//	off  3   substring expression: -3 < 2
//	off  4   substring expression: -3 < 3
//
// and the same two shapes again on a list of two with `-5`. So it is the
// numbers in the sentence and nothing else: which slices are refused, and
// what they come back as where they are not, is the same either way.
func (r *Runner) positionalSliceBound(e *syntax.ParamExpr, end, start int) (int, int) {
	if !r.slicesThePositionals(e) {
		return end, start
	}
	if start <= 0 {
		return end, start
	}
	return end - 1, start - 1
}

func sliceElems(elems []string, off int, e *syntax.ParamExpr, r *Runner) []string {
	lenWord := e.Arg2
	if off < 0 {
		off += len(elems)
		if off < 1 && r.slicesThePositionals(e) &&
			r.sem().NegativePositionalOffsetStopsAtTheFirst == Yes {
			// Counted back from the end, the positional list starts at `$1`:
			// the `$0` positionalSliceElems put on the front is reached by an
			// offset written as 0 and by nothing else. See
			// Semantics.NegativePositionalOffsetStopsAtTheFirst.
			off = 1
		}
	}
	if off < 0 && r.offsetBeforeTheStartIsEmpty(e) {
		return nil
	}
	if off < 0 {
		off = 0
	}
	if off >= len(elems) && lenWord != nil && !r.rangeRefused &&
		r.sem().ListSliceNegativeLengthIsAnError != Yes && r.sem().SubstringNegativeLengthIsEmpty != Yes {
		// Nothing to slice, and still the length is read and its end held to
		// the offset in the dialect that counts a negative length from the
		// end: measured 2026-10-03 on zsh 5.9.2, `a=(ax bx cx)` with
		// `${a[@]:3:-1}` is `substring expression: 2 < 3` and `b=();
		// ${b[@]:0:-1}` is `-1 < 0`, where bash and ksh93 answer empty at 0.
		// Read rather than asked, the refusal included: the two dialects that
		// answer otherwise have already said so on the axes above, and every
		// other reading of an offset at the end is the empty list this
		// returned before.
		if n := r.numOf(lenWord, e, nil); n < 0 && !r.rangeRefused {
			if end := len(elems) + n; end-off < 0 &&
				r.sem().SubstringEndBehindTheStart == SubstringEndBehindStartIsRefused {
				reportEnd, reportStart := r.positionalSliceBound(e, end, off)
				r.substringEndBehindTheStart(lenWord, reportEnd, reportStart)
			}
		}
		return nil
	}
	if off > len(elems) {
		return nil
	}
	out := elems[off:]
	if lenWord == nil || r.rangeRefused {
		// As in substring above: one complaint per range.
		return out
	}
	n := r.numOf(lenWord, e, nil)
	if n < 0 && off < len(elems) {
		// The subject decides, not the sign: the same `-1` is a valid
		// length for a *string* in bash and a refusal for a list, in one
		// shell (#1735). Asked only where there is something to slice —
		// bash's `${a[@]:3:-1}` on three elements is empty at status 0, and
		// so is the same slice of an empty array, so an offset at or past
		// the end is answered before the length is looked at.
		if r.ask(r.sem().ListSliceNegativeLengthIsAnError, "a negative length refusing a list slice") {
			// The length as *written*, which is what the one shell that
			// refuses blames: `${a[@]:1:1-$n}` names `1-$n` and not the -2
			// it came to.
			r.diagf("%s\n", Wording(r.diag().ListSliceNegativeLength,
				"%[1]s: substring expression < 0", syntax.PrintWord(lenWord)))
			r.expandErr = true
			// A range, like the reader below: measured, POSIX mode does not
			// sharpen this refusal either. See Runner.badRange.
			r.badRange = true
			return nil
		}
		if r.unspecified {
			return nil
		}
		// And where it is not refused the two spellings still part: one
		// dialect answers a negative length with nothing at all and the
		// others count it from the end, which is the axis the string form
		// beside this one already asks.
		if r.ask(r.sem().SubstringNegativeLengthIsEmpty, "a negative substring length") {
			return nil
		}
		// And the same bound the string spelling asks about, in the column
		// that takes a negative length on a list at all: an end behind the
		// offset draws the identical sentence there. See
		// interp/substringendbehindstart.go.
		end := len(elems) + n
		if end-off < 0 {
			reportEnd, reportStart := r.positionalSliceBound(e, end, off)
			if r.substringEndBehindTheStart(lenWord, reportEnd, reportStart) {
				return out
			}
			return nil
		}
	}
	// A length of 0 over a table still takes a word, in the dialect that
	// counts a table's words from one. See Runner.tableSliceLength.
	n = r.tableSliceLength(e, n)
	if n < 0 {
		n = len(elems) + n - off
	}
	if n < 0 {
		n = 0
	}
	if n > len(out) {
		n = len(out)
	}
	return out[:n]
}

// numOf evaluates a word as a number, for a substring's offset and length.
//
// An expression rather than a numeral, for the reason a subscript is one:
// `${x:1+1:2}` is `cd` of `abcdef` in every shell on the panel that has
// substrings, and taking a numeral alone made it `ab` — an offset of 0, which
// is a wrong answer that looks like a right one.
//
// e is the expansion the range belongs to and tail is the rest of the range as
// written, because a failure here is named in three shapes rather than one:
// bash puts the parameter in front of the arithmetic sentence, ksh93 blames the
// offset together with everything after it, and zsh gives the bare sentence.
// Both extras are ignored where the dialect wants neither.
func (r *Runner) numOf(w *syntax.Word, e *syntax.ParamExpr, tail *syntax.Word) int {
	if w == nil {
		return 0
	}
	// An arithmetic expression is not a pathname, so the operand is expanded
	// without matching anything: `${x:(i):2}` is an offset of `i`, and its
	// parentheses are the expression's grouping rather than a pattern group
	// that the dialect with glob qualifiers would read as a list.
	restore := r.withoutGlobbing()
	endText := r.readingQuotedText()
	marked := r.rangeSegmentText(w)
	endText()
	restore()
	// The marks are the evaluator's alone. Everything below shows the text
	// instead, and one printed into a log is a stray NUL — the same carve-out
	// arithTreeOver makes. See stripArithValueMarks.
	text := stripArithValueMarks(marked)
	if tail != nil && strings.TrimSpace(text) == "" && r.lang().ParamSubstringOffsetTakesALeadingColon {
		// An offset with nothing in it, ahead of a length, in the dialect
		// whose offset expression takes a leading colon: there the range is
		// one expression, read after it is expanded, and an empty offset
		// leaves the colon at its front. Measured 2026-10-03 on ksh93u+:
		// `w=; ${x:$w:2}` is `:2: arithmetic syntax error` exactly as the
		// written `${x::2}` is, and `${x: :2}` is ` :2: …`, the blank kept.
		// With no length behind it the empty offset is zero there too:
		// `${x:$w}` is the whole value. See
		// syntax.Dialect.ParamSubstringOffsetTakesALeadingColon.
		restore := r.withoutGlobbing()
		whole := text + ":" + stripArithValueMarks(r.rangeSegmentText(tail))
		restore()
		if _, err := r.expressionValue(whole); err != nil {
			r.diagf("%s\n", Wording(r.diag().SubstringRangeError, "%[2]s",
				r.paramSubject(e), r.expressionFailure(whole, err)))
			r.expandErr = true
			r.badRange = true
			r.rangeRefused = true
			return 0
		}
	}
	// The range's own reader, not the subscript's: an offset that expanded
	// to nothing is zero in every column, where the same emptiness in a
	// subscript is refused in one of them.
	n, err := r.expressionValue(marked)
	if err != nil {
		// What is *blamed* is not always what was evaluated: one dialect
		// names the offset together with everything after it in the range.
		// Extending the text before evaluating it instead was a second,
		// invented failure — `${x:2:1+}` reported that `2:1+` would not parse
		// and then that `1+` would not, where the shell reports the one.
		blame := r.rangeSegmentBlame(w, rangeWritten(e, w), text)
		if tail != nil && r.diag().SubstringErrorNamesTheWholeRange {
			// The tail through the same reader, because the protection is
			// applied to each half and the halves are then joined: measured,
			// `${s:1+:(2)}` blames `1+:\(2\)` rather than leaving the half
			// that was not evaluated as it was written.
			restore := r.withoutGlobbing()
			blame += ":" + r.rangeSegmentBlame(tail, rangeWritten(e, tail),
				stripArithValueMarks(r.rangeSegmentText(tail)))
			restore()
		}
		r.diagf("%s\n", Wording(r.diag().SubstringRangeError, "%[2]s",
			r.paramSubject(e), r.expressionFailure(blame, err)))
		r.expandErr = true
		// And that what failed was a **range**, which is what keeps POSIX
		// mode from sharpening the give-up over it — see Runner.badRange,
		// and Runner.failedExpansion, which is the door it is read at. A
		// flag that outlives this expansion, unlike rangeRefused below.
		r.badRange = true
		// One complaint per range, which is unanimous: `${x:&&:&&}` is one
		// line in bash 5.3 and one in ksh93u+, and we wrote two — the
		// offset's and then the length's. See Runner.rangeRefused.
		r.rangeRefused = true
		return 0
	}
	return n
}

// rangeWritten is the text a range's half was written with, where the tree
// still knows it. Both halves are kept on the expansion by the parser; which
// one this word is is settled by identity rather than by position, so a
// synthetic expansion carrying the same words answers the same.
func rangeWritten(e *syntax.ParamExpr, w *syntax.Word) string {
	switch {
	case e == nil || w == nil:
		return ""
	case w == e.Arg:
		return e.ArgText
	case w == e.Arg2:
		return e.Arg2Text
	}
	return ""
}

// rangeSegmentBlame is one half of a range as a *diagnostic* names it, which
// is not the text that was evaluated: the complaint quotes back what the
// script wrote, **before quote and backslash removal**.
//
// Measured 2026-09-15 under `env -i PATH=/usr/bin:/bin` with `x=abc`:
//
//	                     bash 5.3.15            ksh93u+
//	${x:'&&'}            `'&&'`                 `'\&\&'`
//	${x:\&\&}            `\&\&`                 `\\\&\\\&`
//	i='&&'; ${x:$i}      `&&`                   `\&\&`
//
// So the two columns agree about *which characters* are quoted back and part
// only over the pattern protection one of them applies on top — which is
// SubstringRangeQuotesPatternCharacters and is already asked. A parameter the
// range read from is expanded first and its value carries no quoting of the
// script's, which is the third row and the reason this is not simply the
// source text: `$i` is blamed as `&&`.
//
// evaluated is what to fall back to, and it is the answer wherever the half
// holds anything but plain text — an expansion, a substitution — since there
// the characters the script wrote are not the ones the reader saw.
func (r *Runner) rangeSegmentBlame(w *syntax.Word, written, evaluated string) string {
	if written == "" || w == nil || !wordIsPlainText(w) {
		return evaluated
	}
	text := strings.TrimSpace(written)
	if !strings.ContainsAny(text, rangePatternCharacters) {
		return text
	}
	// The same protection the evaluated text already went through, and the
	// same question: asked once per range half, and the answer here can only
	// be the one taken there a moment ago.
	if !r.ask(r.sem().SubstringRangeQuotesPatternCharacters,
		"a substring range having its pattern characters protected before it is read") {
		return text
	}
	return escapeRangePatternCharacters(text)
}

// wordIsPlainText reports whether a word is literal characters and nothing
// else — no expansion, no substitution — so that what the script wrote is
// still recoverable from its source.
func wordIsPlainText(w *syntax.Word) bool {
	for _, s := range w.Spans {
		if s.Kind != syntax.Literal {
			return false
		}
	}
	return true
}

// rangeSegmentText is one half of a substring range as the evaluator receives
// it: the source read the way an arithmetic expression is read, trimmed, and —
// where the dialect protects them — its pattern characters escaped.
//
// The escaping is not a diagnostic's doing even though a diagnostic is where
// it shows. It happens to the text before anything reads it, so the shell that
// does it cannot evaluate a range holding one of those characters at all; the
// backslashes in `\(-2\): arithmetic syntax error` are the protected text
// being blamed rather than a sentence formatted with escapes. See
// Semantics.SubstringRangeQuotesPatternCharacters.
func (r *Runner) rangeSegmentText(w *syntax.Word) string {
	marked := strings.TrimSpace(r.rangeExpansion(w))
	text := stripArithValueMarks(marked)
	if !strings.ContainsAny(text, rangePatternCharacters) {
		// Asked only where there is something to protect, which is the rule
		// the modifier reading beside it follows: under either answer
		// `${x:1:2}` is the same range, so a dialect that has not chosen has
		// nothing to be refused over.
		return marked
	}
	if !r.ask(r.sem().SubstringRangeQuotesPatternCharacters,
		"a substring range having its pattern characters protected before it is read") {
		return marked
	}
	// The one dialect that protects refuses every range holding a bracket,
	// so nothing it reads afterwards can tell a value's bracket from the
	// script's and the marks have no consumer left.
	return escapeRangePatternCharacters(text)
}

// rangeExpansion is a substring range's half with its substitutions performed.
//
// A range is arithmetic, and wherever a value or a quotation can have put a
// bracket inside one the script wrote the word is expanded **marked**, so the
// bracket scanner behind the reader still knows which brackets were the
// script's. Measured on bash 5.3.20, 2026-09-22, from a script file, with
// `s=abcdefghij` and an associative `A` holding `]` at 5 and `%` at 2:
//
//	                        ${s:0:…}          $(( … ))
//	A[']']                  5                 5
//	A["]"]                  A[]]: refused     A[]]: refused
//	A[\]]                   A[]]: refused     A[]]: refused
//	k=']';    A[$k]         5                 5
//	kk='$(echo %)'; A[$kk]  2, nothing run    2, nothing run
//
// The joined word answers none of them: quote removal has taken row one's
// apostrophes off before a reader sees them, and rows four and five arrive as
// a bare `]` and a bare `$(` that the next reader takes for syntax of its own.
// Semantics.ArithSubscriptRereadsItsExpandedText is what decides whether the
// marks are honored, and it is already answered for every arithmetic site, so
// the range asks no axis of its own (#3047, #3303).
//
// Only where the word can carry one, which is settled from its spans before
// anything is expanded rather than by expanding it twice: `${s:1+1:2}` and
// `${s:$i:2}` have no bracket of the script's for a value's to be told apart
// from, and they take the reading they have always taken.
func (r *Runner) rangeExpansion(w *syntax.Word) string {
	if !wordOpensASubscript(w) {
		return r.joinWord(r.rangeBackslashesRestored(rangeSingleQuotesKept(w)))
	}
	return r.markedSubscriptWord(w, r.rangeProtectsSpan)
}

// rangeProtectsSpan is which of a range's spans are content rather than
// syntax, and it is a **narrower** set than a condition's operand protects.
//
// Rows two and three of the table above are the measurement, and the same
// two spellings hold inside `[[ … ]]` in the same shell: `[[ a["]"] -eq 5 ]]`
// and `[[ a[\]] -eq 5 ]]` are both true there and both refused here. So an
// apostrophe protects a bracket in a range and a double quote and a
// backslash do not, where a condition's operand takes all three — which is
// why the two callers of the marking part over this function rather than
// sharing one rule.
func (r *Runner) rangeProtectsSpan(sp syntax.Span) bool {
	if sp.Kind != syntax.Literal {
		// An expansion's result, and whether it is read back as syntax is
		// the axis every other arithmetic site asks. Asked here rather than
		// once for the whole word so that a range whose only quoting is the
		// script's own never reaches it.
		return !r.ask(r.sem().ArithSubscriptRereadsItsExpandedText,
			"a subscript's expanded text being read again as subscript syntax")
	}
	// A quotation the script wrote, and the marking stands in for the
	// apostrophes themselves: they are what the reader would have honored,
	// and the word arrives with them already removed. So it follows the
	// dialect flag that says the reader honors them at all, which is what
	// makes `$(( a[']'] ))` and `${s:0:a[']']}` one answer rather than two.
	return sp.Quoting == syntax.SingleQuoted && r.lang().ArithSubscriptQuoting
}

// wordOpensASubscript reports whether a word wrote an unquoted `[` and then
// went on to a span that is not plain unquoted text — a quotation, an
// expansion, a substitution — so that what the span produces lands inside
// brackets the script wrote.
//
// Read off the spans rather than off the finished text, because the finished
// text cannot say which of its brackets were written: an arrived bracket is
// the same byte. The same distinction markedSubscriptWord draws while it
// expands, asked before the expansion so that a range with nothing to decide
// is not expanded twice to find out.
func wordOpensASubscript(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	open := false
	for _, sp := range w.Spans {
		if sp.Kind == syntax.Literal && sp.Quoting == syntax.Unquoted {
			for i := 0; i < len(sp.Value); i++ {
				switch sp.Value[i] {
				case '[':
					open = true
				case ']':
					open = false
				}
			}
			continue
		}
		if open {
			return true
		}
	}
	return false
}

// rangePatternCharacters is the alphabet the protection covers, measured a
// character at a time rather than assumed from any pattern set this
// implementation already has: a set written twice is a set that comes apart.
const rangePatternCharacters = `()|&*?[]}\`

// escapeRangePatternCharacters puts a backslash in front of each of them.
func escapeRangePatternCharacters(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if strings.IndexByte(rangePatternCharacters, text[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// paramSubject is the parameter as a diagnostic names it: the name, and the
// subscript when one was written — `${a[@]:1+}` is blamed on `a[@]`.
func (r *Runner) paramSubject(e *syntax.ParamExpr) string {
	if e == nil {
		return ""
	}
	if e.Src != "" {
		// A nested expansion has no name to be the subject, and the text it
		// was written as is the only thing a reader can find in the script:
		// a refusal about `${${(P)h}[(x)y]}` names that rather than the
		// `arr[(x)y]` the inner resolved to. Src is set for exactly the
		// nodes with nothing else to name — a nesting, and an expansion the
		// grammar could not read.
		return e.Src
	}
	if e.Index == nil {
		return e.Name
	}
	if (e.Name == "@" || e.Name == "*") && !e.Index.Start.IsValid() {
		// A subscript nobody wrote: the positional parameters taken as a
		// list carry one so the array path can read them, and `${@:#}` is
		// named `@` and not `@[@]` — measured on bash 5.3.20, 2026-10-04.
		// See Runner.positionalsAsList.
		return e.Name
	}
	// The subscript as it was *written*, flag group included: a diagnostic
	// about `${a[(re)x]}` that named `a[x]` would name a subscript the
	// script does not contain. Every subscript of a chain, for the same
	// reason: a refusal about `${m[k][2]}` that named `m[2]` would name a
	// key the table has never held.
	sub := e.Name
	for _, lead := range e.Leading {
		sub += "[" + r.subscriptText(lead.Index) + "]"
	}
	return sub + "[" + r.subscriptText(e.Index) + "]"
}

// trim removes a matching prefix or suffix.
//
// Doubling the operator is what selects the longer match; there is no
// greediness syntax inside the pattern, so the search order is the whole
// implementation. A pattern that does not match removes nothing.
// trimWith and replaceWith resolve the caret axis for the pattern before
// handing it to the matcher, which has no Runner and should not need one.
// changeCase is `^`, `,` and `~` and their doubled forms.
//
// The operator carries a *pattern* saying which characters to convert, and it
// is matched against one character at a time: `${x^^[ab]}` on `abc` is `ABc`,
// not `ABC`. Discarding the pattern and converting everything was a silent
// wrong answer — the script asked for a subset and got the lot, with status 0.
//
// An empty pattern means every character, which is what `?` would say. The
// single forms look only at the first character, and leave the string alone
// when the pattern does not match it: `${x^b}` on `abc` is `abc`.
func (r *Runner) changeCase(value string, e *syntax.ParamExpr) string {
	return r.changeCaseWith(value, r.patternOf(e.Arg), e)
}

// changeCaseWith is changeCase with the pattern already expanded, so a caller
// applying one operator to many values expands its word once.
func (r *Runner) changeCaseWith(value, pattern string, e *syntax.ParamExpr) string {
	if value == "" {
		return value
	}
	convert := unicode.ToUpper
	switch e.Op {
	case syntax.ParamLower, syntax.ParamLowerFirst:
		convert = unicode.ToLower
	case syntax.ParamToggle, syntax.ParamToggleFirst:
		convert = toggleCase
	}
	// In the C locale only ASCII letters are letters, so `${x^^}` on café is
	// CAFé. What an *unset* locale is splits the panel and is the dialect's
	// answer; caseMapper asks, and is the one place that narrowing lives.
	convert = r.caseMapper(value, convert)
	first := e.Op == syntax.ParamUpperFirst ||
		e.Op == syntax.ParamLowerFirst ||
		e.Op == syntax.ParamToggleFirst

	o := r.patternOpts(pattern, value)
	o.holdWhere()
	var b strings.Builder
	for i, c := range value {
		if (pattern == "" || matchPattern(pattern, string(c), o)) &&
			(!first || i == 0) {
			b.WriteRune(convert(c))
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

// toggleCase swaps a letter's case and leaves anything else alone.
func toggleCase(c rune) rune {
	if unicode.IsUpper(c) {
		return unicode.ToLower(c)
	}
	return unicode.ToUpper(c)
}

func (r *Runner) trimWith(value, pattern string, e *syntax.ParamExpr) string {
	// A literal pattern records here where the same literal in a condition
	// does not, which is measured and is why the record is turned on without
	// asking whether the pattern is one — see interp/patternrecord.go.
	//
	// The refusal flag and the matchWhere are the Runner's own while no
	// other trim holds them, which is what holdWhere and a `bool` escaping
	// would otherwise allocate on every `${x#pat}` a loop runs (#6353).
	// Nothing outlives the trim that holds a reference to either — a report
	// carries spans and the subject, never the matchWhere — so both are
	// handed back when the trim returns, and a trim reached while one is
	// running allocates as before.
	borrowed := !r.trimWhereBusy
	var bad *bool
	if borrowed {
		r.trimWhereBusy = true
		r.trimBad = false
		bad = &r.trimBad
		defer func() { r.trimWhereBusy = false }()
	} else {
		bad = new(bool)
	}
	o, refused := r.operandPatternOpts(pattern, bad, value)
	if refused {
		// The value stands where the shell gave up over the pattern. Nothing
		// reads it — fatalPattern has already set the control flow — and
		// handing back a trimmed text instead would be publishing a span the
		// shell refused to take.
		return value
	}
	// The one span-choosing operator that reads a `~(K)` group. `%%` is the
	// same anchor with the other length preference and does not, and neither
	// does either prefix trim — which is a quirk of that shell rather than a
	// rule, and is measured at patternOpts.tildeGlobRead.
	o.tildeGlobRead = e.Op == syntax.ParamTrimSuffix
	o.nth = r.matchIndexFlag(e)
	o = r.recordingPatternOpts(o, pattern)
	if o.where == nil && borrowed {
		r.trimWhere = matchWhere{}
		o.where = &r.trimWhere
	}
	op, search := r.trimOpFor(e.Op, pattern, o), searchingFlag(e)
	if !search && tildeFlavorSearches(pattern, o) {
		// A flavor that searches makes the trim a span removal. See
		// tildetrimsearch.go.
		op, search = tildeSearchingTrimOp(op), true
		o.tildeAnchorsReadTheSubject = true
	}
	out, m := trim(value, pattern, op, o, r.armOrder(), search)
	if r.metABadExpansionPattern(*bad, pattern) {
		return value
	}
	r.publishMatch(m)
	r.recordPatternMatch(m)
	return out
}

// armOrder is the axis a longest prefix trim asks when the arms of an
// alternation take different lengths — see interp/trimarm.go — with the
// question left in a closure so that it is asked only at the disagreement.
func (r *Runner) armOrder() armOrder {
	return armOrder{answer: r.sem().LongestMatchTakesTheWrittenArm, r: r}
}

// askArmOrder is the question armOrder puts at the disagreement. A method
// rather than a closure built per expansion, which allocated on every trim.
func (r *Runner) askArmOrder() bool {
	return r.ask(r.sem().LongestMatchTakesTheWrittenArm,
		"`${x##pat}` and `${x//pat/rep}`, where the arms of an "+
			"alternation take different lengths")
}

// replaceWith substitutes a matching span, expanding the replacement text
// once per match where — and only where — the pattern reports something.
//
// Both halves are measured, and the difference is visible rather than a
// saving. A pattern that reports fills `$match` or `$MATCH` before each
// replacement, so each one has to be expanded again to read them:
// `x=abcd; ${x//(#b)(b)(c)/[$match[1]]}` is `a[b]d` and
// `${x//(#m)[bc]/<$MATCH:$MBEGIN>}` is `a<b:2><c:3>d`. A pattern that
// reports nothing leaves the replacement the same text every time, and the
// shell expands it **once**: `x=aaa; ${x//a/$RANDOM}` repeats one number
// three times and `i=0; ${x//a/$((++i))}` is `111`, where the same two with
// a `(#b)` in front are three different numbers and `123`.
//
// So this is not an optimization with a behavior consequence, it is the
// behavior. Expanding unconditionally per match made `${x//a/$((++i))}`
// count, and cost four times the run time of a substitution over a long
// value for the trouble.
func (r *Runner) replaceWith(value, pattern string, e *syntax.ParamExpr) string {
	return r.replaceWithReading(value, pattern, e, nil)
}

// replaceWithReading is replaceWith with somewhere to keep what one element
// learned for the next, for a list that applies one expansion's operator to
// each of its elements. nil reads everything afresh.
func (r *Runner) replaceWithReading(value, pattern string, e *syntax.ParamExpr, held *listReplacement) string {
	pattern, e = r.readAnchor(pattern, e)
	if e.Anchor == '#' && strings.HasPrefix(pattern, "%") && r.sem().ReplacementAnchorsCombine == Yes {
		return r.replaceWhole(value, pattern[1:], e, held)
	}
	if pattern == "" && e.Anchor == 0 && !r.emptyPatternFires(value) {
		return value
	}
	if pattern == "" && e.Anchor != 0 && !r.anchoredEmptyPatternFires() {
		return value
	}
	var cached *func(string) string
	if held != nil {
		cached = &held.reading
	}
	var bad bool
	o, refused := r.listReplacementPattern(pattern, &bad, value, e, held)
	if refused {
		return value
	}
	// One spelling of "read the replacement", used by both branches. It is
	// `replacementOf` and not `joinWord` because a replacement is **text**
	// and not a pattern (#1337), and having the two branches read it two
	// ways is exactly how that fix would come undone in the branch nobody
	// looks at.
	repl := r.replacementWord(e)
	var out string
	if !reportsAMatch(o) {
		// Read once per expansion, whether or not anything matches —
		// `s=xx; ${s/b/$(echo X >&2)}` writes X in bash 5.3.20, ksh93u+ and
		// zsh 5.9.2 — and once for a whole list rather than once per
		// element: `set -- ab cd ab; ${@/b/$(echo Z >&2)}` writes Z once in
		// all three, measured 2026-10-02 (#5394). The list's applier hands
		// in the reading it already made; see elementOpApplier.
		if cached == nil {
			cached = new(func(string) string)
		}
		if *cached == nil {
			*cached = r.replacementFor(repl)
			// Read once and before the walk, so the walk tests every
			// character under whatever the reading assigned (#7991).
			r.rereadClassParameters(&o)
		}
		with := *cached
		// The **first** match writes the record, measured: `v=hello;
		// ${v//[lo]/X}` leaves `l` and not the `o` the last one matched. The
		// replacement is still read once, which is why this branch and not
		// the reporting one below is where a recorded match lands.
		first := true
		out = replace(value, pattern, e, o, r.armOrder(), r.emptyMatchDeclined,
			func(m matchReport, matched string) string {
				if first {
					r.recordPatternMatch(m)
					first = false
				}
				return with(matched)
			})
	} else {
		// A replacement that expands nothing cannot read what a match
		// published, and nothing else runs between one match and the next,
		// so only the last match's report is ever seen — and it is published
		// when the walk is done rather than once per match, each of which
		// rewrote three arrays (#6380). A replacement that expands anything
		// at all still gets each match's report before it is read, which is
		// what `${x//(#b)(?)/$match[1]$mbegin[1]}` shows: `a1b2c3` on `abc`.
		// Unless a scope lint is on: each publish is an assignment it judges,
		// and zsh 5.9.3 judges one per match even where the replacement
		// expands nothing — `${x//(#b)(?)/-}` over `abc` inside a function is
		// three rounds of sentences (#7995).
		inert := replacementIsInert(repl) && r.scopeWarningsAreOff()
		var last matchReport
		held := false
		// A replacement read per match can move what a class reads, and the
		// next match is tested under what it left (#7991). An inert one
		// cannot, so the walk is handed nothing to ask.
		var reread func(*patternOpts) bool
		if !inert {
			reread = r.rereadClassParameters
		}
		with := func(m matchReport, matched string) string {
			if inert {
				last, held = m, true
			} else {
				r.publishMatch(m)
			}
			return r.replacementFor(repl)(matched)
		}
		out = replaceRereading(value, pattern, e, o, r.armOrder(), r.emptyMatchDeclined, with, reread)
		if held {
			r.publishMatch(last)
		}
	}
	// Asked after the walk because only the matcher reads a bracket a
	// `[:name:]` left open — see metABadExpansionPattern. The value stands
	// where the pattern was refused.
	if r.metABadExpansionPattern(bad, pattern) {
		return value
	}
	return out
}

// replacementIsInert reports whether expanding w could not run anything or
// read any parameter: every span is literal text, and an unquoted one holds
// only characters that stand for themselves. A `~` or an `=` is left out
// because either can reach a lookup a script may have hooked, and a
// character nobody has thought about lands on the side that publishes.
func replacementIsInert(w *syntax.Word) bool {
	if w == nil {
		return true
	}
	for _, s := range w.Spans {
		if s.Kind != syntax.Literal {
			return false
		}
		if s.Quoting == syntax.Unquoted && !inertText(s.Value) {
			return false
		}
	}
	return true
}

// readAnchor decides whether the `#` or `%` the parser took off the front of
// a span replacement's pattern is an anchor at all.
//
// The parser reads one wherever the dialect has `${x/pat/rep}`, because the
// two are spelled as one construct — and BusyBox ash has the replacement and
// no anchors, so there the character is the pattern's own first byte and the
// pattern is `#a` rather than `a` anchored at the start. Measured: with
// `w='x#ay%bz'`, `${w/#a/Q}` is `xQy%bz` there, the `#a` found *inside* the
// value, which no other reading produces. See Semantics.ReplacementAnchors.
//
// Putting the character back here rather than refusing the anchor in the
// parser is what keeps `syntax.Core()` out of it: every column **accepts**
// `${v/#a/X}`, so acceptance is not what differs and a grammar flag would
// have had to claim one shell's reading for the whole core.
//
// The character goes back on through the dialect's own mark set, so it
// arrives as an ordinary character in a dialect that would otherwise read it
// as a pattern operator. e is copied rather than written through: the
// expression belongs to the parsed script and is expanded again on the next
// pass over the same line.
//
// Asked only where an anchor was written, so an ordinary `${v/a/X}` puts no
// question to the dialect.
func (r *Runner) readAnchor(pattern string, e *syntax.ParamExpr) (string, *syntax.ParamExpr) {
	if e.Anchor == 0 {
		return pattern, e
	}
	if !r.ask(r.sem().ReplacementAnchors, "`${v/#pat/rep}`: the anchored span replacement") {
		return r.unanchored(pattern, e)
	}
	if e.All && !r.ask(r.sem().GlobalReplacementAnchors,
		"`${v//#pat/rep}`: an anchor after the global spelling") {
		return r.unanchored(pattern, e)
	}
	return pattern, e
}

// unanchored is the character going back on the front of the pattern, which
// is what a column that does not read it there has in hand: the pattern is
// `#a` and not `a` anchored at the start.
//
// One function for the two refusals above rather than a copy each, because
// the two are the same act — a second copy is how the escaping would come to
// differ between a column with no anchors at all and a column with no anchor
// in the global spelling.
func (r *Runner) unanchored(pattern string, e *syntax.ParamExpr) (string, *syntax.ParamExpr) {
	plain := *e
	plain.Anchor = 0
	return escapePatternMetaIn(string(e.Anchor), r.markedMeta()) + pattern, &plain
}

// anchoredEmptyPatternFires is whether an *anchored* span replacement whose
// pattern is empty gets as far as matching.
//
// EmptyReplacementPattern is the same question at the unanchored spelling and
// has a different answer, which is why the two are separate axes: ksh93
// declines this anchor and takes every other one. See
// Semantics.AnchoredEmptyReplacementPattern.
func (r *Runner) anchoredEmptyPatternFires() bool {
	return r.ask(r.sem().AnchoredEmptyReplacementPattern,
		"`${v/#/X}`: an anchored replacement whose pattern is empty")
}

// emptyPatternFires is whether an unanchored span replacement whose pattern
// is empty gets as far as matching at all.
//
// The three readings are Semantics.EmptyReplacementPattern, and this is the
// only place the axis is asked: a pattern with a byte in it never reaches
// here, so the common path answers no question. Where it says yes, the
// ordinary matcher takes over and the empty pattern behaves as any other
// pattern that matches the empty string — including the end-of-value rule,
// which is why `${v///X}` on `abc` is `XaXbXc` and not `XaXbXcX`.
func (r *Runner) emptyPatternFires(value string) bool {
	switch r.emptyReplacementPattern() {
	case EmptyReplacementPatternMatchesEveryPosition:
		return true
	case EmptyReplacementPatternMatchesAnEmptyValue:
		// The one position such a value has is also its end, and a value
		// with no units has no preceding step to have consumed it.
		return value == ""
	}
	// Nothing, and an unanswered axis, which is reported and then declines.
	return false
}

// replacementPattern is operandPatternOpts for the pattern of a **span
// replacement** — `${v/pat/rep}`, its global and anchored spellings, and the
// deleting form with no replacement.
//
// One field differs, the case fold, and the split is measured rather than
// reasoned: 2026-09-11 on bash 5.3.15 with `v=ABC`, after `shopt -s
// nocasematch`,
//
//	${v//b/X}   AXC      ${v#a}    ABC
//	${v/#a/Y}   YBC      ${v%c}    ABC
//	${v/%c/Z}   ABZ      ${v^^b}   ABC
//
// So it is not "parameter expansion is exempt from the fold". The trims and
// the case-change operator really are exempt and the substitution is not, and
// a probe that used `${x#a}` alone could not tell the two apart — which is
// what the comment on MatchFoldsCase was written from (#1969).
//
// Symmetric, and the whole matcher rather than a prefix test: with the option
// on, `v=abc; ${v//B/X}` is `aXc`, and so are `${v//[B]/X}` and `${v//b?/X}`,
// so what folds is the comparison inside the pattern and not the pattern's
// text. `nocaseglob` reaches none of this — measured, `shopt -s nocaseglob`
// leaves `${v//b/X}` at `ABC` — which is why the fold read here is the
// matching option and not the globbing one.
//
// It is not an axis. Only one shell in the panel has an option that turns
// MatchFoldsCase on at all, so no second dialect can disagree about where its
// answer reaches; a Semantics field here would have exactly one shell able to
// answer it.
//
// zsh has an option *spelled* `nocasematch` and it is not this one: there the
// name reaches `=~` alone, so it wires RegexFoldsCase and deliberately never
// arrives here. Measured 2026-09-13 — `setopt nocasematch; v=ABC;
// ${v//b/X}` is `ABC` in real zsh (#2622). The shared spelling is why that
// belongs in a comment rather than in a reader's memory.
func (r *Runner) replacementPattern(pattern string, bad *bool, subjects ...string) (patternOpts, bool) {
	o, refused := r.operandPatternOpts(pattern, bad, subjects...)
	o.fold = r.MatchOption(MatchFoldsCase)
	o.foldWide = o.fold && r.caseFoldReachesBeyondASCII(append([]string{pattern}, subjects...)...)
	return o, refused
}

// reportsAMatch is whether a pattern fills `$MATCH` or `$match` when it
// matches, read off options that were built for it.
//
// Named once because two replacements turn on it — the span one above and the
// whole-element one in elementreplace.go — and it is the whole of what
// decides that a replacement is read again for each match rather than once.
func reportsAMatch(o patternOpts) bool {
	return o.where != nil && o.where.plan.reports()
}

// patternReports is reportsAMatch for a caller holding only the pattern text.
func (r *Runner) patternReports(pattern string) bool {
	return reportsAMatch(r.patternOpts(pattern))
}

func trim(value, pattern string, op syntax.ParamOp, o patternOpts, arm armOrder, search bool) (string, matchReport) {
	lo, hi, m, ok := trimSpan(value, pattern, op, o, arm, search)
	if !ok {
		return value, matchReport{}
	}
	// A span touching either end leaves a slice of the value rather than a
	// new string, and every trim without `(S)` on it touches one — a prefix
	// trim's span begins at 0 and a suffix trim's ends at the length. Named
	// rather than left to the general expression, which is not free:
	// concatenating `"" + value[hi:]` copies what the slice would have
	// shared, 13KB a call on the prompt cache that
	// BenchmarkLongestPrefixTrimOnAPromptCache is cut from.
	switch {
	case lo == 0:
		return value[hi:], m
	case hi == len(value):
		return value[:lo], m
	}
	return value[:lo] + value[hi:], m
}

// matched is trim's other half: the part the pattern took rather than the part
// it left, and nothing at all when it took none.
//
// It is `(M)`'s projection of the span, and the flag no longer reaches it
// through a wrapper of its own: `(M)`, `(B)`, `(E)`, `(N)` and `(R)` may be
// written together and have to report **one** match, so the five leave
// through Runner.trimReport holding one span (#2153). What is left here is
// the pairing itself — this and trim above are the two halves of the same
// split, asserted directly by interp/patternedge_test.go.
//
// One flag turns a trim into this — the same operator, the same match, the
// other side of the same split — which is why it shares trimSpan rather than
// scanning again. Measured: `${(M)v#h*l}` on `hello` is `hel` where
// `${v#h*l}` is `lo`, and `${(M)v#zzz}` is empty where `${v#zzz}` is `hello`.
//
// The span is what makes the pair hold under `(S)` for nothing: a searching
// trim takes a piece out of the middle, and the two halves of the split are
// still "the value without it" and "it". Measured, `${(SM)str%%X*}` on
// `aXbXc` is `Xc` beside `${(S)str%%X*}`'s `aXb`.
func matched(value, pattern string, op syntax.ParamOp, o patternOpts, arm armOrder, search bool) string {
	lo, hi, _, ok := trimSpan(value, pattern, op, o, arm, search)
	if !ok {
		return ""
	}
	return value[lo:hi]
}

func trimsPrefix(op syntax.ParamOp) bool {
	return op == syntax.ParamTrimPrefix || op == syntax.ParamTrimPrefixLong
}

// trimTakesLongest is the doubled spelling of either trim: the operator that
// asks for as much match as it can have where the single one asks for as
// little.
func trimTakesLongest(op syntax.ParamOp) bool {
	return op == syntax.ParamTrimPrefixLong || op == syntax.ParamTrimSuffixLong
}

// trimLeavesTildeLeftUnread is the one operator that does not read a ksh93
// `~(l)` anchor: `%`, the **shortest** suffix trim.
//
// `l` pins a match to the start of the subject, and a suffix trial hands the
// matcher a piece that begins wherever it begins — so on a suffix trim the
// anchor has something to refuse at every trial but the whole value. ksh93u+
// refuses none of them on `%` and all of them on `%%`, which is measured
// rather than reasoned: the reading is keyed on the **operator** and not on
// the end the trim is pinned to.
//
// Measured on ksh93u+ 2012-08-01, 2026-09-27, `-c` under `env -i` with a
// scratch `HOME`, `v=abcd` unless the row says otherwise:
//
//	${v%d}          abc    (control) the trim without a group
//	${v%~(r)d}      abc    (control) and the anchor a suffix trial holds
//	${v%~(l)d}      abc    so `l` was not read
//	${v%~(l)cd}     ab
//	${v%~(l)?cd}    a      nor on a wildcard
//	${v%b~(l)cd}    a      nor written mid-pattern
//	${v%%d}         abc    (control) the doubled trim without a group
//	${v%%~(l)d}     abcd   and **there** it is read
//	${v%%~(l)cd}    abcd
//	${v%%~(l)*d}    empty  the one piece that begins the subject
//	v=xyxy          ${v%~(l)xy} is xy and ${v%%~(l)xy} is xyxy
//
// The `%%` rows are the pair that says this is not "a suffix trim never reads
// `l`": the same pattern on the same value answers differently with the
// operator doubled, on two values, so the operator is what the rule is keyed
// on. `${v%%~(l)*d}` is the third of them and is the row that says `%%` is
// really reading the anchor rather than failing for some other reason — there
// the piece does begin the subject, the anchor holds, and the whole value
// goes.
//
// A **prefix** trim is not the mirror image of this and is left alone: `r`
// really is read by both spellings there — `${v#~(r)a}` and `${v##~(r)a}` are
// each `abcd` — so there is one operator here and not two.
//
// Why ksh93u+ reads `l` on one of a pair of operators and not on the other is
// not measured; only that it does, on five spellings of the pattern and two
// values.
func trimLeavesTildeLeftUnread(op syntax.ParamOp) bool {
	return op == syntax.ParamTrimSuffix
}

// trimSpan is the piece of the value a trim's pattern took: where it begins,
// where it ends, and whether the pattern matched at all.
//
// A span rather than a split point, because `(S)` lets the piece come out of
// the middle — see interp/searchflag.go. The unflagged operators are the same
// span with one end pinned, so both readings leave through here and a fix to
// one cannot miss the other.
//
// Two readings of *which* match, rather than one, where the operator asks for
// the longest and the right-hand end of the match is free to move: the length
// reading below, and the written-arm reading in interp/trimarm.go. Both are
// found and the axis is asked only where they land in different places, so a
// pattern with no alternation — and one whose arms agree — never reaches an
// unanswered dialect's refusal.
func trimSpan(value, pattern string, op syntax.ParamOp, o patternOpts, arm armOrder,
	search bool,
) (int, int, matchReport, bool) {
	o.tildeLeftUnread = trimLeavesTildeLeftUnread(op)
	lo, hi, m, ok := spanByLength(value, pattern, op, o, search)
	if !ok || !writtenArmReaches(op, search) || !arm.reaches() {
		return lo, hi, m, ok
	}
	arms, prepared := newArmSearch(pattern, o)
	if !prepared {
		return lo, hi, m, ok
	}
	defer arms.release()
	hi, m = armEnd(value, pattern, o, arms, arm, lo, hi, m)
	return lo, hi, m, true
}

// armEnd is where a match beginning at start ends once the written-arm
// reading has had its say: the length reading's end, unless a dialect prefers
// the arm that was written first and the two land in different places.
//
// One function for the trims and for the substitution, because it is one
// rule. It was the trim's alone, and a substitution takes the longest match
// at each position exactly as `${x##pat}` does — so the arm the matcher would
// have preferred was decided before the matcher was consulted there too, and
// `${w//(a|ab)/X}` on `abc` was `Xc` where zsh 5.9.2 says `Xbc` (#2152).
//
// The axis is asked **only where the two readings differ**, which is what
// keeps an unanswered dialect from being refused for having written an
// alternation at all.
func armEnd(value, pattern string, o patternOpts, arms armSearch, arm armOrder,
	start, end int, m matchReport,
) (int, matchReport) {
	j, decided := arms.endAt(value, o, start, end)
	if !decided || j == end {
		return end, m
	}
	if !arm.asked() {
		return end, m
	}
	// The edge is the written arm's and the report is the whole pattern's:
	// matchGroup prefers a written arm on its own, so matching the pattern
	// the script wrote against the piece this reading chose fills `$match`
	// with the same arm the search took.
	if armOK, armReport := matchPatternIn(pattern, value[start:j], value, start, o); armOK {
		return j, armReport
	}
	return end, m
}

// writtenArmReaches is where the two readings can land in different places at
// all: the operator asks for the longest match, and the end of that match is
// free rather than pinned to the end of the value.
//
// A longest *prefix* trim is the unflagged case, and `(S)` adds the searching
// suffix trim to it — under that flag a suffix match need not reach the end,
// so the arms have a length to disagree about. The unflagged suffix trim is
// the boundary and is measured rather than reasoned: `v=abcbc`, and both
// `${v%%(bc|cbc)}` and `${v%%(cbc|bc)}` are `ab` on zsh 5.9.2, the longest
// match in either written order, where `${(S)v%%(b|bc)}` on `abc` is `ac` and
// `${(S)v%%(bc|b)}` is `a`.
func writtenArmReaches(op syntax.ParamOp, search bool) bool {
	return trimTakesLongest(op) && (trimsPrefix(op) || search)
}

// spanAsked is called with each piece spanByLength hands the matcher, and is
// nil outside a test: how many pieces a trim asks about is the one measure of
// what its analyses skipped that does not depend on the clock.
var spanAsked func(lo, hi int)

// spanByLength is trimSpan's length reading: the piece of the value the
// pattern matches, chosen by where a match may begin and by how much of one
// the operator asked for.
//
// One walk with two orders on it, and the orders are the whole of what the
// four operators and the `(S)` flag disagree about:
//
//	where a match may begin   a prefix trim pins it to 0 and a suffix trim
//	                          lets it move; under (S) both let it move, and
//	                          the search runs from the start for `#` and
//	                          from the end for `%`
//	where it may end          a suffix trim pins it to the end of the value
//	                          and a prefix trim lets it move; under (S) both
//	                          let it move
//
// With one end pinned the other carries the length choice, which is why an
// unflagged suffix trim walks its *starts* shortest-first for `%` where the
// prefix trim walks its ends that way. Under the flag the start order is the
// search direction and the end order is the length choice, both at once.
func spanByLength(value, pattern string, op syntax.ParamOp, o patternOpts,
	search bool,
) (int, int, matchReport, bool) {
	o.holdWhere()
	prefix := trimsPrefix(op)
	// `~(g)` asks for the same thing the doubled spelling does, at the one
	// trim where the request has anywhere to go — see tildeGreedyTrim, which
	// is where the rows are and why a suffix trim is not one of them.
	longest := trimTakesLongest(op) || tildeGreedyTrim(pattern, prefix, o)
	stops := unitStops(value, o)
	last := len(stops) - 1

	// What each end of the pattern requires of a piece, and how much subject
	// it could consume at all, so that a candidate the pattern could not
	// match whatever the subject holds is skipped rather than handed to the
	// matcher. See interp/patternspan.go for why both are allowed to ask too
	// little and never too much.
	pb := patternBoundsOf(pattern, &o)
	head, tail, edges := pb.head, pb.tail, pb.edges
	least, most, bounded := pb.least, pb.most, pb.bounded

	first, final, step := 0, last, 1
	switch {
	case !search && prefix:
		// Pinned at the start: there is one place a match may begin.
		final = 0
	case !search && !prefix:
		// Pinned at the end, so the start is the length choice: the longest
		// suffix begins earliest and the shortest begins latest.
		if !longest {
			first, final, step = last, 0, -1
		}
	case search && !prefix:
		// The match that begins closest to the end, which the vendor manual
		// is explicit is not the one that *ends* closest to it.
		first, final, step = last, 0, -1
	}

	// And for a pattern with no upper bound, the ends a match from each start
	// could reach, so that the walk asks the matcher only about those — the
	// pass the substitution makes, for the same reason. See
	// interp/substreach.go: the set may hold an end the matcher refuses and
	// never lacks one it accepts, and the matcher's answer is still the one
	// taken, so which end wins is decided exactly as before.
	//
	// It is what an alternation needs, because the edge literals above refuse
	// any pattern holding a `|`. F-Sy-H's git chroma trims each option group
	// with `${(M)e##\(*\)(:add|:del)}`, and on a 359-byte group that was every
	// prefix handed to the matcher, each a full walk of the `*`: about 1.35ms
	// an expansion here against under 25us in zsh 5.9.2 (#7275). One pass
	// from the start says no end is reachable, and the matcher is asked once.
	//
	// **Only where the end is free to move.** An unflagged suffix trim pins
	// it to the end of the value, so each start has one candidate and the
	// pass would cost what the one match it could skip costs.
	//
	// **And only once the matcher has said no.** The pass reads the subject
	// from the start onwards, which a trim whose first candidate matches
	// never needed to: `${v##*/}` asks about the longest prefix the edge
	// literals admit and takes it, and building the set first made that trim
	// about 40% slower over a 40-byte path. So the first question is asked
	// as it always was, and the set is built at the first miss — which is
	// where the walk starts asking questions whose answer may be no.
	reachable := !bounded && (prefix || search)
	var rs *reachSet
	var reach *reachEnds
	defer func() { rs.release() }()

	// The `I` flag: which match, counted one per starting position in the
	// direction the search runs. See matchIndexFlag for the rows.
	want := 1
	if search && o.nth > 1 {
		want = o.nth
	}
	found := false
	var firstLo, firstHi int
	var firstM matchReport
	for a := first; ; a += step {
		lo := stops[a]
		// The ends this start admits, narrowed to the ones the pattern could
		// fill. A bounded pattern of n bytes leaves exactly one candidate at
		// each start rather than one per remaining unit.
		low, high := a, last
		if !search && !prefix {
			low, high = last, last
		}
		if bounded {
			low = max(low, sort.SearchInts(stops, lo+least))
			high = min(high, sort.SearchInts(stops, lo+most+1)-1)
		}
		if reach != nil && !reach.from(lo) {
			// Nothing starting here can match, so no end is asked about.
			low, high = 1, 0
		}
		// The candidate ends, walked in the order the operator asked for.
		// `at` rather than a range so that one loop serves both directions;
		// on the 13.5KB subject BenchmarkLongestPrefixTrimOnAPromptCache
		// carries, that indexing costs this trim about 15% against the two
		// hard-coded walks it replaces — measured, and kept, because the
		// alternative is a second walk for `(S)` to drift away from and the
		// figure it is 15% of is 57us against the 2139ms the analysis in
		// interp/patternspan.go took off this same expansion.
		at, ahead := low, 1
		if longest {
			at, ahead = high, -1
		}
		for n := high - low; n >= 0; n-- {
			hi := stops[at]
			at += ahead
			if reach != nil && !reach.may(hi) {
				continue
			}
			piece := value[lo:hi]
			if !edgeLiteralsFit(piece, head, tail, edges) {
				continue
			}
			// The piece is matched where it sits, so a `(#s)` matches only a
			// piece starting at 0 and a `(#e)` only one ending at the last
			// unit. Measured on zsh 5.9.2, `x=abcd; ${x#ab(#e)}` leaves
			// `abcd` alone where `${x#abcd(#e)}` empties it.
			if spanAsked != nil {
				spanAsked(lo, hi)
			}
			if ok, m := matchPatternIn(pattern, piece, value, lo, o); ok {
				want--
				if want == 0 {
					return lo, hi, m, true
				}
				if !found {
					found, firstLo, firstHi, firstM = true, lo, hi, m
				}
				break
			}
			if reachable {
				// The first miss, so the analysis is built — once, whatever it
				// answers — and asked about this start before the next end.
				reachable = false
				if r, ok := newReachSet(pattern, o); ok {
					rs, reach = r, newReachEnds(r, value, stops)
					if !reach.from(lo) {
						break
					}
				}
			}
		}
		if a == final {
			break
		}
	}
	if found && !prefix {
		// A backward search asked for more matches than there are takes the
		// first one after all, which is measured rather than tidy — see
		// matchIndexFlag. A forward one takes none.
		return firstLo, firstHi, firstM, true
	}
	return 0, 0, matchReport{}, false
}

// replace substitutes a matching span, once or everywhere.
//
// The anchored forms match only at one end, which is what `/#` and `/%` mean.
// with is handed both the match report the pattern filled and the **text**
// the match took, which is what an `&` in the replacement stands for. The
// text is passed rather than read back off the report because the report
// carries a span only where the pattern asked for one — a plain `b` fills
// nothing — and the ampersand is read whatever the pattern was.
//
// `(S)` is the order the spans at a position are walked in and nothing else:
// shortest first where the operator otherwise takes the longest, and the same
// turn for the two anchored forms. Every rule below about empty matches and
// about making progress is written against whichever span came back, so the
// flag inherits all of them — see interp/searchflag.go.
//
// arm is the written-arm reading a substitution shares with the trims, and it
// reaches exactly where the *longest* match is wanted and the end of it is
// free to move: the unanchored forms and `/#`, but not `/%`, which pins the
// end, and not under `(S)`, which asks for the shortest.
//
// **Those last two are skipped rather than guarded against**, and the
// difference matters to a reader: asking there could not change an answer, so
// the condition below buys the preparation rather than a behavior. `/%` never
// consults it because its branch has no free end to move. And under `(S)` the
// arm search is bounded above by the shortest match, which is the *minimum*
// over every variant — so no variant can match shorter, and the first one
// that matches at all matches exactly there. Mutating either condition away
// leaves every test passing, which is the proof rather than a gap in them.
//
// Measured on zsh 5.9.2 with `w=abc`:
//
//	${w//(a|ab)/X}     Xbc    the arm that was written first
//	${w//(ab|a)/X}     Xc
//	${w/(|a)/X}        Xabc   an empty arm is an arm
//	${w/%(c|bc)/X}     aX     the anchor pins the end: no disagreement
//	${w/%(bc|c)/X}     aX
//	${(S)w//(a|ab)/X}  Xbc    shortest first, in either written order
//	${(S)w//(ab|a)/X}  Xbc
//
// declined resolves Semantics.ReplacementEmptyMatchDeclined, and is a
// function rather than a value because an unanswered axis is *reported* when
// it is read: calling it at the top would refuse every substitution instead
// of the two shapes the readings disagree about. Both call sites below are
// reached only by a pattern that matched empty.
//
// See armEnd, which is the whole of the rule, and interp/trimarm.go for the
// search behind it.
func replace(value, pattern string, e *syntax.ParamExpr, o patternOpts, arm armOrder,
	declined func() EmptyMatchDeclinedPolicy, with func(matchReport, string) string,
) string {
	return replaceRereading(value, pattern, e, o, arm, declined, with, nil)
}

// replaceRereading is replace, with reread asked after each replacement where
// it is not nil: it may move what o's classes read, and reports whether it
// did, so that the rest of the walk is tested under the new value (#7991).
func replaceRereading(value, pattern string, e *syntax.ParamExpr, o patternOpts, arm armOrder,
	declined func() EmptyMatchDeclinedPolicy, with func(matchReport, string) string,
	reread func(*patternOpts) bool,
) string {
	o.holdWhere()
	// Every position a match may start or end at, in order, and there is one
	// more of them than there are units. They are unit boundaries rather than
	// byte offsets, so a pattern is never handed half of a character —
	// `${s//?/X}` on a three-character string is `XXX` and not `XXXXXXXXX`.
	stops := unitStops(value, o)

	// How much subject this pattern could possibly consume. Every loop below
	// walks spans and asks the matcher about each one, and a span outside
	// these bounds is one the pattern cannot fill however the subject reads —
	// so the question is skipped rather than asked. See patternspan.go for
	// why the bound is allowed to be too wide and never too narrow.
	pb := patternBoundsOf(pattern, &o)
	lo, hi, bounded := pb.least, pb.most, pb.bounded

	shortest := searchingFlag(e)

	// Prepared once for the whole substitution rather than at each position:
	// resolving the arms rewrites the pattern text, and a global substitution
	// asks at every unit of the subject. Not prepared at all for the two
	// spellings whose answer it could not change — see the note above.
	var arms armSearch
	takesTheArm := !shortest && e.Anchor != '%' && arm.reaches()
	if takesTheArm {
		arms, takesTheArm = newArmSearch(pattern, o)
		if takesTheArm {
			defer arms.release()
		}
	}

	switch e.Anchor {
	case '#':
		return replaceAtTheStart(value, pattern, stops, pb, shortest, o, takesTheArm, arms, arm, with)
	case '%':
		return replaceAtTheEnd(value, pattern, stops, pb, shortest, o, with)
	}

	// The characters every match begins with, so that the scan can jump to
	// the next place they occur rather than asking the matcher at each unit
	// in between. A position the head does not begin at is one no span
	// starting there can match, and the walk below writes such a position
	// through unchanged — so a jump over a run of them writes the run
	// through and is the same string. Never an empty match either: a
	// pattern that requires bytes cannot match none, which is what leaves
	// the empty-match rules below untouched by the jump. See
	// interp/patternspan.go for why the head may ask too little and never
	// too much, and #6356 for what asking at every unit cost.
	head, edges := pb.head, pb.edges
	jump := edges && head != ""

	var b strings.Builder
	// Where the match before this one ended, so that an empty match sitting
	// on it can be recognized. -1 until something has matched.
	lastEnd := -1
	// The two bounds below as cursors into stops. Both targets only move
	// forward as the position does, so a cursor that walks finds the same
	// index a binary search from scratch would, and for the whole scan
	// rather than once per position — which was a third of a literal
	// substitution's time on a 1.6KB subject (#6356).
	topAt, bottomAt := 0, 0
	// And for a pattern with no upper bound, the ends a match from each
	// position could reach, so that the span walk asks the matcher only
	// about those. See interp/substreach.go: the set may hold an end the
	// matcher refuses and never lacks one it accepts, and the matcher's
	// answer is still the one taken.
	var reach *reachEnds
	if !bounded {
		if r, ok := newReachSet(pattern, o); ok {
			defer r.release()
			reach = newReachEnds(r, value, stops)
		}
	}
	for k := 0; k < len(stops); {
		i := stops[k]
		if jump {
			var found bool
			if k, found = jumpToTheHead(value, head, stops, k, &b); !found {
				return b.String()
			}
			i = stops[k]
		}
		// The match at this position the operator asked for, so `*` behaves
		// as it does everywhere else rather than matching empty and looping.
		end := -1
		var rep matchReport
		// Bounded to the spans the pattern could *fill* rather than running
		// to the end of the subject. For a pattern of four ordinary
		// characters that is one span instead of one per remaining unit,
		// which is the whole of #1398.
		top := len(stops) - 1
		bottom := k
		if bounded {
			topAt, bottomAt = boundCursors(stops, i, lo, hi, topAt, bottomAt)
			top, bottom = topAt-1, max(k, bottomAt)
		}
		mFirst, mFinal, mStep := top, bottom, -1
		if shortest {
			mFirst, mFinal, mStep = bottom, top, 1
		}
		if reach != nil && !reach.from(i) {
			// Nothing starting here can match, so no span is asked.
			bottom, top = 1, 0
		}
		for m := mFirst; bottom <= top; m += mStep {
			// Every span tried is a piece of value and is matched as one,
			// so a `(#s)` matches only the span starting at 0 and a `(#e)`
			// only the one ending at the last unit. Measured:
			// `x=XbXcX; ${x//(#s)X/-}` is `-bXcX`, not `-b-c-`.
			if reach == nil || reach.may(stops[m]) {
				ok, got := matchPatternIn(pattern, value[i:stops[m]], value, i, o)
				if ok {
					end, rep = stops[m], got
					break
				}
			}
			if m == mFinal {
				break
			}
		}
		if end >= 0 && takesTheArm {
			// The position is settled; the arm may still move where the
			// match ends. Asked here rather than inside the span walk above
			// because the two readings agree about *where* a match begins
			// and differ only about how much of one to take.
			end, rep = armEnd(value, pattern, o, arms, arm, i, end, rep)
		}
		if end == i && lastEnd == i && declined() == EmptyMatchDeclinedAfterAMatch {
			// An empty match where the match before it ended. One reading
			// takes it and the other refuses to replace twice in the same
			// place, and this is one of the two positions they part on:
			// `v=abc` under `@(b|)` is `<>a<><>c` where it is taken and
			// `<>a<>c<>` where it is not.
			end = -1
		}
		if end < 0 || end == i && pattern != "" && !matchPattern(pattern, "", o) {
			if i < len(value) {
				b.WriteString(value[i:stops[k+1]])
			}
			k++
			continue
		}
		b.WriteString(with(rep, value[i:end]))
		lastEnd = end
		if reread != nil && reread(&o) {
			// The replacement moved what a class reads, and the rest of
			// the walk is tested under the new value (#7991). What was
			// worked out from the old one goes: the matcher's memo of
			// dead ends, the end analysis, and the arm search, each of
			// which read the class's members. The bounds and the head do
			// not — a bracket is one unit whatever it holds, and never a
			// literal head.
			o.where.ready = false
			reach = nil
			if takesTheArm {
				arms, takesTheArm = newArmSearch(pattern, o)
			}
		}
		if !e.All {
			b.WriteString(value[end:])
			return b.String()
		}
		if end == len(value) {
			// A match that ended at the end of the value leaves nothing to
			// scan, so the empty match waiting at the final stop is not a
			// second match. Without this, a pattern that can match empty
			// replaces once more than it matched: `${v//*/X}` on a non-empty
			// value is one X, because the `*` took the whole of it.
			return b.String()
		}
		if end == i {
			// An empty match must still make progress, and the unit it steps
			// over may be the last one — in which case the scan is over
			// rather than reaching the end of the value as one more position
			// to try.
			//
			// **The same position reached by a failed match is still tried**,
			// which is what makes this a rule about the step and not about
			// the position. Measured on zsh 5.9.2 with extended_glob and
			// `v=abc`, four patterns that differ only in what happens at the
			// `c`:
			//
			//	${v//x#/-}          -a-b-c   empty at 2, so 3 is not a
			//	                             position — not `-a-b-c-`
			//	${v//(#e)/-}        abc-     nothing matched at 2, so 3 is
			//	${v//(x#|(#e))/-}   -a-b-c   empty at 2 again, and the arm
			//	                             that could fire at 3 does not
			//	${v//((#s)|(#e))/-} -abc-    empty at 0, nothing at 1 or 2
			//
			// A value with no units at all has no preceding step and keeps
			// its one match: `${(q):-}`'s empty string under `//x#/-` is `-`.
			if i < len(value) {
				b.WriteString(value[i:stops[k+1]])
			}
			k++
			if k < len(stops) && stops[k] == len(value) && endOfValueDeclined(value, pattern, o, declined) {
				return b.String()
			}
			continue
		}
		for stops[k] < end {
			k++
		}
	}
	return b.String()
}

// boundCursors walks replaceRereading's two cursors into stops forward to a
// match from i: topAt to sort.SearchInts(stops, i+hi+1) and bottomAt to
// sort.SearchInts(stops, i+lo), walked rather than searched. Split out of
// replaceRereading (#7907).
func boundCursors(stops []int, i, lo, hi, topAt, bottomAt int) (int, int) {
	for topAt < len(stops) && stops[topAt] < i+hi+1 {
		topAt++
	}
	for bottomAt < len(stops) && stops[bottomAt] < i+lo {
		bottomAt++
	}
	return topAt, bottomAt
}

// jumpToTheHead writes value through from stops[k] to the next place head
// occurs, and answers the stop the scan goes on from. Where head does not occur
// again it writes the rest of value and answers false. Split out of
// replaceRereading (#7907).
func jumpToTheHead(value, head string, stops []int, k int, b *strings.Builder) (int, bool) {
	i := stops[k]
	next := strings.Index(value[i:], head)
	if next < 0 {
		b.WriteString(value[i:])
		return k, false
	}
	if next > 0 {
		// The first unit boundary at or past the occurrence. One that lands
		// inside a character is matched from the boundary after it, which
		// asks the matcher a question it may answer no to and so can change
		// nothing.
		j := k
		for stops[j] < i+next {
			j++
		}
		b.WriteString(value[i:stops[j]])
		k = j
	}
	return k, true
}

// replaceAtTheStart is replaceRereading for `${v/#pattern/…}`, anchored at the
// start, so the end is the length choice: measured, `v=abcabc` gives
// `${v/#a*b/X}` as `Xc` and `${(S)v/#a*b/X}` as `Xcabc`. arms is asked only
// where takesTheArm. Split out of replaceRereading (#7907).
func replaceAtTheStart(value, pattern string, stops []int, pb armBound, shortest bool, o patternOpts,
	takesTheArm bool, arms armSearch, arm armOrder, with func(matchReport, string) string,
) string {
	first, final, step := len(stops)-1, 0, -1
	if shortest {
		first, final, step = 0, len(stops)-1, 1
	}
	for k := first; ; k += step {
		if spanCouldMatch(stops[k], pb.least, pb.most, pb.bounded) {
			if ok, m := matchPatternIn(pattern, value[:stops[k]], value, 0, o); ok {
				end := stops[k]
				if takesTheArm {
					end, m = armEnd(value, pattern, o, arms, arm, 0, end, m)
				}
				return with(m, value[:end]) + value[end:]
			}
		}
		if k == final {
			return value
		}
	}
}

// replaceAtTheEnd is replaceRereading for `${v/%pattern/…}`, anchored at the
// end, so the start is the length choice: `${v/%b*c/X}` is `aX` and
// `${(S)v/%b*c/X}` is `abcaX`. Split out of replaceRereading (#7907).
//
// Nothing here asks the written-arm reading, and that is the whole of why: the
// end is pinned, so every match at a given start is the same length and the
// arms have nothing to disagree about. Measured, `x=abc` gives `aX` for both
// `${x/%(c|bc)/X}` and `${x/%(bc|c)/X}`.
func replaceAtTheEnd(value, pattern string, stops []int, pb armBound, shortest bool, o patternOpts,
	with func(matchReport, string) string,
) string {
	first, final, step := 0, len(stops)-1, 1
	if shortest {
		first, final, step = len(stops)-1, 0, -1
	}
	for k := first; ; k += step {
		i := stops[k]
		if spanCouldMatch(len(value)-i, pb.least, pb.most, pb.bounded) {
			if ok, m := matchPatternIn(pattern, value[i:], value, i, o); ok {
				return value[:i] + with(m, value[i:])
			}
		}
		if k == final {
			return value
		}
	}
}

// endOfValueDeclined is whether the scan stops at the end of the value it has
// just stepped onto after an empty match, which is the second of the two
// positions Semantics.ReplacementEmptyMatchDeclined parts the panel on.
//
// The match is tried before the axis is read, and that order is the point: a
// pattern that cannot match there produces the same result under either
// reading, so asking would refuse a substitution over a question that could
// not have changed its answer.
func endOfValueDeclined(value, pattern string, o patternOpts, declined func() EmptyMatchDeclinedPolicy) bool {
	if ok, _ := matchPatternIn(pattern, "", value, len(value), o); !ok {
		return true
	}
	return declined() != EmptyMatchDeclinedAfterAMatch
}

// unitStops is every position a match may begin or end at: each unit boundary
// of value, and the end of it. One byte apart where a unit is a byte, and one
// character apart where a unit is a character.
func unitStops(value string, o patternOpts) []int {
	// Where every unit is a byte the stops are 0 to len(value), and for a
	// value of ordinary length that is a slice of one table every caller
	// shares — the callers only read it — rather than one built per trim.
	if len(value) < len(byteStops) && (!o.chars || isASCII(value)) {
		return byteStops[: len(value)+1 : len(value)+1]
	}
	stops := make([]int, 0, len(value)+1)
	for i := 0; ; i += o.unitWidth(value[i:]) {
		stops = append(stops, i)
		if i == len(value) {
			return stops
		}
	}
}

// byteStops is 0, 1, 2 and on: unitStops for a value whose units are bytes.
// Read only.
var byteStops = func() (t [512]int) {
	for i := range t {
		t[i] = i
	}
	return t
}()

// substringRange is `${x:…}`, which is a substring in three of the panel and
// is *either* a substring or a modifier list in the fourth.
//
// The reading is decided before anything is evaluated, because in the shell
// that has both the two spellings are identical: `${x:h}` is a modifier there
// and arithmetic on an unset `h` everywhere else. Asked only where a segment
// actually begins with an unquoted letter, so `${x:1:2}` needs no answer from
// anyone.
func (r *Runner) substringRange(value string, e *syntax.ParamExpr) string {
	// Each range answers for itself: the flag says the *offset of this one*
	// was refused, so the length of the next range in the same word is still
	// read.
	r.rangeRefused = false
	defer func() { r.rangeRefused = false }()
	if (e.Arg2 != nil && e.Arg2Text == "" || e.Arg2 == nil && e.ArgText == "") &&
		r.ask(r.sem().SubstringRangeReadsModifiers,
			"a substring range beginning with a letter being a modifier list") {
		// A segment written with nothing in it is an empty modifier in the
		// grammar that reads one, and that is refused naming nothing.
		// Measured 2026-10-02 on zsh 5.9.2: `${str:0:}`, `${str:}` and
		// `${str::}` are each `unrecognized modifier` and end the line,
		// where `${str:0: }` — a blank, not nothing — is the empty string
		// at 0, and an empty *offset* before a length is 0: `${str::2}` is
		// `rt` (#5151).
		r.refuseModifier(e, "")
		return ""
	}
	if rangeReadsAsAModifier(e.Arg, e.ArgText) {
		if !r.ask(r.sem().SubstringRangeReadsModifiers,
			"a substring range beginning with a letter being a modifier list") {
			// Not this dialect's reading, so the letter is a name in an
			// expression like any other.
			return substring(value, r.numOf(e.Arg, e, e.Arg2), e, r)
		}
		out, ok := r.applyModifiers(value, r.modifierSegments(
			modifierSource(e.ArgText, e.Arg), modifierSource(e.Arg2Text, e.Arg2), e.Arg2 != nil,
		), e)
		if !ok {
			return ""
		}
		return out
	}
	// The offset is a number and the length may still be a modifier, applied
	// to what the offset left: `${x:2:t}` is the tail of `${x:2}`.
	if e.Arg2 != nil && rangeReadsAsAModifier(e.Arg2, e.Arg2Text) &&
		r.ask(r.sem().SubstringRangeReadsModifiers,
			"a substring range beginning with a letter being a modifier list") {
		sliced := substring(value, r.numOf(e.Arg, e, nil), &syntax.ParamExpr{
			Name: e.Name, Op: e.Op, Arg: e.Arg,
		}, r)
		out, ok := r.applyModifiers(sliced, r.modifierSegments(modifierSource(e.Arg2Text, e.Arg2), "", false), e)
		if !ok {
			return ""
		}
		return out
	}
	// Or a length *and then* a modifier list, which is a third shape and not
	// a variation of either: `${x:1:5:t}` is the tail of the five characters
	// from offset one. The parser splits a range once, so `5:t` arrives whole
	// and reached the evaluator as an expression — an arithmetic failure over
	// a range every shell with modifiers reads without complaint.
	if lenWord, mods, ok := splitLengthFromModifiers(e.Arg2); ok &&
		r.ask(r.sem().SubstringRangeReadsModifiers,
			"a substring range beginning with a letter being a modifier list") {
		sliced := substring(value, r.numOf(e.Arg, e, lenWord), &syntax.ParamExpr{
			Name: e.Name, Op: e.Op, Arg: e.Arg, Arg2: lenWord,
		}, r)
		out, ok := r.applyModifiers(sliced, mods, e)
		if !ok {
			return ""
		}
		return out
	}
	// A range with a *third* segment, in a dialect that has no modifiers to
	// make of it. bash reads the rest as one expression and complains about
	// the arithmetic; ksh93 refuses the substitution outright.
	if _, _, ok := splitLengthFromModifiers(e.Arg2); ok &&
		r.ask(r.sem().SubstringRangeThirdColonIsABadSubstitution,
			"a substring range with a third colon in it") {
		r.reportBadSubstitution(e)
		return ""
	}
	if r.unspecified {
		return ""
	}
	return substring(value, r.numOf(e.Arg, e, e.Arg2), e, r)
}

// splitLengthFromModifiers separates a length from the modifier list behind
// it, for the one shape the parser cannot split on its own.
//
// A range is split once, at its first colon, so `${x:1:5:t}` gives an offset
// of `1` and a length word holding `5:t`. Splitting further here rather than
// in the parser keeps a range's shape a question about this dialect and not
// about the grammar, which is the same reason modifierSegments splits a
// chain here.
//
// Only where the length is plain unquoted text, which is what the shape is:
// `${x:1:$n:t}` puts an expansion where the split would be, and guessing at
// its colons would be reading a value rather than a range. Such a word is
// left to the evaluator exactly as it was.
func splitLengthFromModifiers(w *syntax.Word) (*syntax.Word, []string, bool) {
	if w == nil || len(w.Spans) != 1 {
		return nil, nil, false
	}
	s := w.Spans[0]
	if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted {
		return nil, nil, false
	}
	head, tail, found := strings.Cut(s.Value, ":")
	if !found || head == "" || tail == "" {
		return nil, nil, false
	}
	return &syntax.Word{
		Spans: []syntax.Span{{Kind: syntax.Literal, Value: head}},
		Start: w.Start, Stop: w.Stop,
	}, strings.Split(tail, ":"), true
}

// substring takes a slice of the value.
//
// The offset and the length count the same units `${#x}` does — characters
// where the dialect and the locale both say so, bytes otherwise — which is
// why it walks a slice of units rather than indexing the string. Measured
// under a UTF-8 locale, `s=héllo; ${s:1:2}` is `él` in bash, ksh93 and zsh
// and `${s:2}` is `llo`; under `LC_ALL=C` the same shells give `é` and `llo`
// with the `é` cut in half, which is what indexing bytes produces.
func substring(value string, off int, e *syntax.ParamExpr, r *Runner) string {
	units := r.markedUnits(value)
	if len(units) != len(value)-strings.Count(value, liveMark)*len(liveMark) &&
		r.ask(r.sem().SubstringCountsBytes, "a substring's numbers counting bytes") {
		// A character wider than a byte, in the dialect that counts the
		// range in bytes anyway: see Semantics.SubstringCountsBytes.
		units = markedBytes(value)
	}
	return strings.Join(substringUnits(units, off, e, r), "")
}

// markedBytes is markedUnits with every unit one byte: the mark stays on the
// unit after it, as it does there.
func markedBytes(w string) []string {
	var out []string
	for i, seg := range strings.Split(w, liveMark) {
		u := singleBytes(seg)
		if i > 0 && len(u) > 0 {
			u[0] = liveMark + u[0]
		}
		out = append(out, u...)
	}
	return out
}

// substringUnits is substring's arithmetic over units already taken apart,
// so the one other subject that is counted in characters — the positional
// list joined into one string, in the dialect that reads it that way — is
// counted by the same rule rather than by a copy of it.
// offsetBeforeTheStartIsEmpty reports whether a substring or slice whose
// offset reaches back past the start answers nothing, reading the length
// first in the one column that does: `${v: -5:$((n=4))}` leaves `n` unset in
// bash and sets it in BusyBox ash, and `${v: -5:-9}` is refused by neither.
// See Semantics.SubstringOffsetBeforeTheStart.
func (r *Runner) offsetBeforeTheStartIsEmpty(e *syntax.ParamExpr) bool {
	switch r.sem().SubstringOffsetBeforeTheStart {
	case SubstringOffsetBeforeStartIsEmpty:
		return true
	case SubstringOffsetBeforeStartIsEmptyAfterTheLength:
		if e.Arg2 != nil && !r.rangeRefused {
			r.numOf(e.Arg2, e, nil)
		}
		return true
	}
	return false
}

func substringUnits(units []string, off int, e *syntax.ParamExpr, r *Runner) []string {
	lenWord := e.Arg2
	if off < 0 {
		off += len(units)
	}
	if off < 0 && r.offsetBeforeTheStartIsEmpty(e) {
		return nil
	}
	if off < 0 {
		off = 0
	}
	if off > len(units) {
		return nil
	}
	if lenWord == nil || r.rangeRefused {
		// A range whose offset was refused evaluates no length: the panel
		// writes one complaint for it and not two. See Runner.rangeRefused.
		return units[off:]
	}
	n := r.numOf(lenWord, e, nil)
	if n < 0 {
		if r.ask(r.sem().SubstringNegativeLengthIsEmpty, "a negative substring length") {
			// One dialect answers a negative length with nothing at all;
			// the others count it from the end.
			return nil
		}
		// A negative length is an offset from the end.
		end := len(units) + n
		n = end - off
		if n < 0 {
			// And the end it computed is behind the offset, which is an
			// axis of its own: two columns refuse it in different words,
			// one hands back the rest of the value, and `end == start` is
			// not this row at all. See interp/substringendbehindstart.go.
			if r.substringEndBehindTheStart(lenWord, end, off) {
				return units[off:]
			}
			return nil
		}
	}
	if n < 0 {
		n = 0
	}
	if off+n > len(units) {
		n = len(units) - off
	}
	return units[off : off+n]
}

// positionalBoundary stands between two parameters while the list is counted
// as one string. A NUL can be in no parameter, so it cannot be mistaken for a
// character one of them holds.
const positionalBoundary = "\x00"

// substringOfTheJoinedList is `${@:o:n}` and `${*:o:n}` where the offset and
// the length count characters of the parameters joined together — see
// Semantics.SubstringOfPositionalsSlicesTheList.
//
// Two widths of joint, measured rather than chosen. A quoted `"${*:o:n}"` is
// the substring of `"$*"` itself, so the joint is IFS's first character and
// is no character at all when IFS is empty: `IFS=; set -- 'a b' c 'd e';
// "${*:1:4}"` is ` bcd` in BusyBox. Everywhere else the joint is one
// character wide whatever IFS holds, and the parameters stay apart on either
// side of it: `"${@:1:4}"` on the same list is the two fields ` b` and `c`,
// `"${@:3}"` is an empty field followed by `c` and `d e` because the offset
// lands on the joint itself, and the unquoted `${*:1:4}` under an empty IFS
// is ` b` and `c` rather than one word. So those come back as elements, and
// what the fields become after that is the list path's ordinary business.
func (r *Runner) substringOfTheJoinedList(e *syntax.ParamExpr, params []string, quoted bool) []string {
	off := r.numOf(e.Arg, e, e.Arg2)
	if quoted && e.Name == "*" {
		joined := strings.Join(params, r.ifsFirst(r.ifs()))
		return []string{strings.Join(substringUnits(r.units(joined), off, e, r), "")}
	}
	var units []string
	for i, p := range params {
		if i > 0 {
			units = append(units, positionalBoundary)
		}
		units = append(units, r.units(p)...)
	}
	fields := []string{""}
	for _, u := range substringUnits(units, off, e, r) {
		if u == positionalBoundary {
			fields = append(fields, "")
			continue
		}
		fields[len(fields)-1] += u
	}
	return fields
}

func (r *Runner) joinWord(w *syntax.Word) string {
	return strings.Join(r.expandWord(w), " ")
}

// substitutedWordText is the text an operator's word comes to where the
// operator takes it as a *value* rather than as fields of the command line:
// the assigning forms `:=` and `::=`, and the word `?` complains with.
//
// Not matched against the filesystem. `u=; printf "<%s>" "${u:=X[a-b]y}"`
// stores those seven characters in all six panel shells — the bracket
// expression never reaches a match on its way into the parameter — and what
// becomes of them afterwards is the ordinary rule for an expansion's result,
// which GlobExpansionResults already answers: bash, bash-as-sh, bash 3.2,
// dash and ksh93 read them back as a pattern, zsh does not. Measured
// 2026-09-08 in a directory holding `Xay` and `Xby`: the five print
// `[Xay][Xby]` from the expansion and `<X[a-b]y>` from the variable, zsh
// prints `[X[a-b]y]` and the same variable.
//
// Matching here stored the listing instead — `Xay Xby`, in the parameter,
// where every shell in the panel keeps the text — and took the question away
// from the axis that owns it (#1500). A diagnostic's word is the same shape:
// `${u?X[a-b]y}` names the word, not the files it would have found.
// A *value*, so the joins inside it are the ones the shell that produced the
// list would make and not a space put in afterwards. Measured 2026-09-20 with
// `set -- 'a:b' c` under `IFS=:`: `${u=$*}` stores `a:b:c` in bash 5.3.20,
// bash 3.2.57, ksh93u+, zsh 5.9.2 and dash 0.5.12, and stored `a b c` here,
// because the word was expanded into fields and those were joined with a
// space. The unsplit expansion is the same one an assignment's right-hand
// side goes through, and `$*` joins on IFS there.
//
// Its own globbing suspension is what the unsplit path already promises, so
// the `withoutGlobbing` this used to hold is not lost with the joinWord it
// guarded.
func (r *Runner) substitutedWordText(w *syntax.Word) string {
	if w == nil {
		// `${x:=}` and `${x::=}` have no word at all, and the unsplit path
		// takes a word rather than the absence of one. joinWord answered
		// this by way of expandWord's own nil test; here it is said out loud.
		return ""
	}
	return r.wordTextNoSplit(w, nil)
}

// diagnosticWordText is the text a `?` complains with, and it is **not**
// substitutedWordText: the panel splits here where it agrees above.
//
// Measured 2026-09-20, `set -- 'a:b' c` under `IFS=:`, `${e?$*}` in a script
// file: bash 5.3.20 and bash 3.2.57 say `e: a b c` — the word expanded into
// fields and the message made of them with a space between — where zsh 5.9.2,
// ksh93u+, dash 0.5.12 and BusyBox ash all say `e: a:b:c`, the value. One
// spelling, two readings, so it is an axis rather than a bug.
//
// The axis is here and not on the shared helper because the *assigning* forms
// are unanimous: `${u:=$*}` stores the value in every column including bash,
// so a switch one level up would record a disagreement the panel does not
// have. See Semantics.DiagnosticWordIsFields for the whole table (#3876).
//
// **Read rather than asked**, which is the split the set-ness sentence below
// makes for the same reason: the operator fires either way and at the same
// status in every column, so there is no behavior to refuse — only which of
// two spellings one word comes to, and the two coincide under every IFS that
// begins with a space. Refusing here would stop a core run over `${x?word}`,
// which is a construct that has nothing to do with the disagreement.
func (r *Runner) diagnosticWordText(w *syntax.Word) string {
	if r.sem().DiagnosticWordIsFields != Yes {
		return r.substitutedWordText(w)
	}
	defer r.withoutGlobbing()()
	return r.joinWord(w)
}

// replacementOf is the text a `${x/pat/rep}` substitutes.
//
// **A replacement is text, not a pattern**, and this is the only reason it
// cannot go through joinWord: that one expands a word the ordinary way, which
// matches it against the filesystem and splits what comes back. So the `*` in
// `${x//b/*}` listed the directory and the list was joined with spaces and
// pushed into the middle of the value — a plausible string at status 0, with
// nothing said (#1337). `${x//b/[Q]}` was the loud half of the same fault: the
// bracket expression matched no file, and in the dialect where that is fatal
// the whole command stopped.
//
// Measured 2026-09-07 across bash 5.3.15, that build as `sh`, bash 3.2.57,
// ksh93 and zsh 5.9.2, in a directory holding a file the pattern would have
// found: `x=abcd; y=${x//b/*}` puts `a*cd` in the variable in all five. The
// tests here ask it through a *quoted* expansion instead, and that is not a
// weaker assertion but the only one that works — an assignment's value is
// expanded with pathname expansion suspended for the whole word, nested
// operands included, so a row written `y=…; echo "$y"` passes with the fault
// in place. The replacement is *expanded* like
// any word — `${x/b/$r}` with `r="p q"` substitutes both words and one space —
// and it is neither globbed nor split while it is being read: the five agree
// on `ap qcd` in the variable, and bash and ksh93 then split the **whole
// expansion** into `[ap]` and `[qcd]` when it is used unquoted, which is the
// ordinary rule for an expansion's result and not the replacement's own.
//
// What happens to the metacharacters *after* they land is that same ordinary
// rule, and it is already answered elsewhere: unquoted, bash and ksh93 read
// the result as a pattern and `a*cd` finds `axcd`, while zsh does not and
// prints the four characters. Both follow from GlobExpansionResults once the
// replacement stops globbing on its own.
func (r *Runner) replacementOf(w *syntax.Word) string {
	if w != nil && r.sem().ExpandedReplacementBackslashQuotesABackslash == Yes {
		// Read rather than asked: every other column leaves the value as it
		// came, which is the line below. See
		// Semantics.ExpandedReplacementBackslashQuotesABackslash.
		return r.wordTextNoSplit(w, func(s syntax.Span, text string) string {
			if s.Quoting != syntax.Unquoted || s.Kind == syntax.Literal {
				return text
			}
			return collapseBackslashPairs(text)
		})
	}
	return strings.Join(r.expandWordNoSplit(w), "")
}

// collapseBackslashPairs reads each backslash in front of a backslash as a
// quote that is spent, and leaves every other backslash as it stands.
func collapseBackslashPairs(text string) string {
	if !strings.Contains(text, `\\`) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && text[i+1] == '\\' {
			i++
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// replacementFor reads the replacement word and answers the function from the
// text a match took to the text that replaces it.
//
// Where the ampersand is not read the answer ignores its argument, and that is
// the whole of the difference between the two states of
// [ReplacementAmpersandIsTheMatch]. The word is expanded here, once per call,
// so a caller that must read the replacement again for each match calls this
// again and one that must not does not — see replaceWith for why that
// distinction is behavior rather than an optimization.
func (r *Runner) replacementFor(w *syntax.Word) func(matched string) string {
	if !r.MatchOption(ReplacementAmpersandIsTheMatch) {
		with := r.replacementOf(w)
		return func(string) string { return with }
	}
	tmpl := r.replacementTemplate(w)
	return func(matched string) string {
		return expandAmpersand(tmpl, matched, backslashProtectsItself)
	}
}

// replacementTemplate is replacementOf with the quoting kept: an `&` or a
// backslash that came from a quoted span comes back marked with a backslash,
// which is the spelling expandAmpersand writes back out as itself.
//
// Quoting is what decides whether an `&` is read, exactly as it decides
// whether a `*` is a pattern — see patternOf, which carries the same rule for
// the other operand of the same operator. Measured on bash 5.3.15 with
// `v=abc`: `${v/b/"&"}`, `${v/b/'&'}`, `${v/b/$'&'}` and `${v/b/\&}` are all
// `a&c`, and with `r='&'` the unquoted `${v/b/$r}` is `abc` where the quoted
// `${v/b/"$r"}` is `a&c`. The enclosing quotes are **not** what is asked —
// `"${v/b/[&]}"` still reads the match — because a span carries the quoting it
// was written in and the operand's own reading is replacementWord's question.
func (r *Runner) replacementTemplate(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	return r.wordTextNoSplit(w, func(s syntax.Span, text string) string {
		if s.Quoting == syntax.Unquoted {
			return text
		}
		return escapeAmpersand(text)
	})
}

// escapeAmpersand marks text that must be written out as itself: an `&` and a
// backslash each take a backslash in front, which is what
// backslashProtectsItself undoes.
func escapeAmpersand(text string) string {
	if !strings.ContainsAny(text, `\&`) {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' || text[i] == '&' {
			b.WriteByte('\\')
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// replacementWord is the replacement operand of `${v/pat/repl}`, chosen
// between the two readings the parser kept.
//
// Arg2Enclosed is nil unless the expansion was double-quoted *and* the two
// readings could come to different text, so this asks the axis only at the
// disagreement: an ordinary `"${v/a/b}"` never reaches it, and neither does
// any unquoted one, where the whole panel agrees with the word reading.
//
// See Semantics.ReplacementOperandTakesTheEnclosingQuoting for the panel, and
// syntax.ParamExpr.Arg2Enclosed for why both readings are parsed rather than
// one being derived from the other: the trees are not the same shape, so the
// choice has to be made before either is expanded.
func (r *Runner) replacementWord(e *syntax.ParamExpr) *syntax.Word {
	if e.Arg2Enclosed == nil && e.OperandUnreadable == nil {
		return e.Arg2
	}
	if r.ask(r.sem().ReplacementOperandTakesTheEnclosingQuoting,
		"a quote in a quoted replacement operand") {
		if e.OperandUnreadable != nil {
			// The enclosed reading is the one that applies and it is the one
			// the parser could not read — so this is where that failure
			// finally belongs. A dialect taking the *word* reading never
			// arrives here, which is why `"${v/a/'$('}"` is `x$(y` in bash
			// 5.3 and ksh93 and a complaint in bash 3.2, from one tree.
			r.refuseUnreadableOperand(e)
			return nil
		}
		return e.Arg2Enclosed
	}
	return e.Arg2
}

// ifs returns the field separators. Unset means the default; set and empty
// disables splitting, which is a different state rather than a degree of it.
func (r *Runner) ifs() (value string, set bool) {
	v, ok := r.getVar("IFS")
	if !ok {
		return " \t\n", false
	}
	return v, true
}

// ifsSpace is the whitespace half of IFS for this dialect: the characters a
// run of which counts as one separator and which come off either end of a
// value. See Semantics.IFSWhitespaceIsEverySpaceCharacter for what splits the
// panel and what was measured.
//
// The guard is the whole reason this is a function rather than a field. Space,
// tab and newline are that half in every column, so a separator set holding
// none of the other three space characters reaches no question at all — which
// is the default IFS, and every `IFS=:` and `IFS=$'\n'` any script ever
// wrote. Only a set that actually names the vertical tab, the form feed or
// the carriage return puts the question, and only there can the two readings
// give different fields.
func (r *Runner) ifsSpace(ifs string) string {
	if !strings.ContainsAny(ifs, "\v\f\r") {
		return ifsSpacePosix
	}
	if r.ask(r.sem().IFSWhitespaceIsEverySpaceCharacter,
		"whether the vertical tab, the form feed and the carriage return are IFS whitespace") {
		return ifsSpaceEvery
	}
	return ifsSpacePosix
}

// splitFields implements docs/spec/grammar/word-splitting.md.
//
// The rule that makes this more than a strings.Split: a run of IFS whitespace
// is one delimiter and leading and trailing runs are discarded, while *each*
// non-whitespace separator delimits — so two adjacent ones produce an empty
// field. A trailing separator is absorbed and a leading one is not, which is
// the asymmetry a symmetric implementation gets wrong.
func splitFields(s, ifs, space string, ifsSet bool, chars func() (string, bool)) []string {
	return splitFieldsLiteral(s, nil, ifs, space, ifsSet, chars)
}

// splitFieldsLiteral is splitFields with some bytes exempt from separating:
// literal[i] true means s[i] is data whatever IFS says. `read` without -r
// feeds it the positions its backslashes escaped, which is what keeps `a\ b`
// one field — by the time the escapes are removed, an escaped space and a
// separating one are the same byte, so only a mask can still tell them
// apart. A nil mask exempts nothing.
func splitFieldsLiteral(
	s string,
	literal []bool,
	ifs, space string,
	ifsSet bool,
	chars func() (string, bool),
) []string {
	return splitFieldsEdges(s, literal, ifs, space, ifsSet, false, false, chars)
}

// splitFieldsEdges is splitFieldsLiteral with the discarding of the outermost
// delimiters made a parameter.
//
// keepEdges false is the ordinary rule above. keepEdges true says a delimiter
// at either end of the value still separates, so n delimiters always give
// n+1 fields: `' a '` is three fields and `”` is one empty one. That is what
// a quoted `${=spec}` measures — see interp/splitflag.go — and it is a
// parameter here rather than a splitter of its own, because everything else
// about the two is the same rule and a copy of it would drift.
//
// escaped says the string is a field in the escaped form rather than plain
// text, which is what every caller splitting the result of an expansion hands
// it. `read` and `${#(w)v}` hand it plain text and pass false. The two cannot
// be told apart by looking, since a backslash is a legal character of a value
// as well as the form's own mark — so it is the caller that knows.
func splitFieldsEdges(s string, literal []bool, ifs, space string, ifsSet, keepEdges, escaped bool,
	chars func() (string, bool),
) []string {
	fields, _, _ := splitFieldsAt(s, literal, nil, ifs, space, ifsSet, keepEdges, escaped, chars)
	return fields
}

// splitFieldsOpenEnd is splitFieldsEdges with the closing delimiter's answer
// reported beside the fields: openEnd says the value ended on a delimiter the
// split wrote no field for.
//
// It is the splitter that answers it rather than a second walk beside the
// splitter, for the reason splitFieldsAt's offsets are reported from here:
// which bytes are a delimiter is a rule with a mask, an escape form and a
// run in it, and a copy of that rule is a second place for it to drift.
func splitFieldsOpenEnd(s string, literal, boundary []bool, ifs, space string, ifsSet, keepEdges, escaped bool,
	chars func() (string, bool),
) ([]string, bool) {
	fields, _, openEnd := splitFieldsAt(s, literal, boundary, ifs, space, ifsSet, keepEdges, escaped, chars)
	return fields, openEnd
}

// separatorWidths gives, for each byte of s, how many bytes of a separator of
// ifs begin there — 0 where none does — and is nil where reading the bytes on
// their own gives the same answer.
//
// The width and not just the fact, because a separator is consumed as well as
// found. A caller told only where one *starts* advances a byte past it and
// hands the rest of the character to the next field, which under `zh_TW.Big5`
// left the backslash half of U+03B1 on the front of it (#4235 from the
// splitting side).
//
// **A separator is a character, not a byte**, and the two part company only
// where `IFS` holds a byte above ASCII: an ASCII byte never occurs inside a
// valid multi-byte character, so an ordinary `IFS` of spaces, tabs, newlines
// or a colon cannot land inside one however the value is encoded. That is why
// this answers nil for nearly every split a script makes, and why the locale
// is asked only for the pair that could disagree.
//
// Measured 2026-09-22 under `LC_ALL=en_US.UTF-8`, `x=$'\xe2\x82\xac'` — the
// euro sign, whose middle byte is 0x82 — with `IFS=$'\x82'; set -- $x`:
// bash 5.3.20 and ksh93u+ both give one field, and zsh 5.9.2 gives one after
// refusing the invalid character and putting `IFS` back. So the panel is
// unanimous that a byte of `IFS` which is not a character of its own does not
// cut a character in half, and splitting on the byte is simply wrong rather
// than a dialect's reading of it.
func separatorWidths(s, ifs string, marks []bool, chars func() (string, bool)) []int {
	if isASCII(ifs) || isASCII(s) || chars == nil {
		return nil
	}
	codeset, wide := chars()
	if !wide {
		return nil
	}
	seps := make(map[string]bool, len(ifs))
	for _, c := range characters(ifs, codeset) {
		seps[c] = true
	}
	widths := make([]int, len(s))
	for i := 0; i < len(s); {
		b, at := dataByteAt(s, i, marks)
		if at >= len(s) {
			break
		}
		if codeset == "" {
			// No character of UTF-8 above ASCII holds a byte below it, so no
			// mark can ever sit inside one and the bytes of a character are
			// contiguous. Reading them off s is both right and cheaper.
			w := characterWidth(s[at:], "")
			if seps[s[at:at+w]] {
				widths[at] = w
			}
			i = at + w
			continue
		}
		// Big5 and Shift-JIS are the two the escaped form can interleave: a
		// trail byte of theirs may be an ASCII one — U+03B1 is `a3 5c`, and
		// `5c` is a backslash (#4235) — so the value's own backslash carries
		// a mark, and the mark stands between the halves of one character.
		// The pair is therefore read off the *data* bytes, and the width
		// recorded is the span in s, marks and all, because that is what the
		// walk has to move past.
		nb, nat := dataByteAt(s, at+1, marks)
		if nat < len(s) && charset.Width(codeset, b, nb) == 2 {
			if seps[string([]byte{b, nb})] {
				widths[at] = nat + 1 - at
			}
			i = nat + 1
			continue
		}
		if seps[string([]byte{b})] {
			widths[at] = 1
		}
		i = at + 1
	}
	return widths
}

// dataByteAt is the first byte of the escaped form at or after i that stands
// for a byte of the value, and where it stands. It answers len(s) for a
// position with nothing but marks left after it.
//
// Three kinds of byte are in the form and only one of them is data. A mark is
// not: it says the byte behind it was quoted, and skipping it is what makes
// `\:` a separator rather than two bytes of a field. valueBackslashMark is
// not itself either, but it stands for one — a backslash the value held — so
// it answers that rather than the `\x00` it is written as. Everything else is
// its own byte.
func dataByteAt(s string, i int, marks []bool) (byte, int) {
	for i < len(s) && marks != nil && marks[i] {
		i++
	}
	if i >= len(s) {
		return 0, len(s)
	}
	if s[i] == valueBackslashMark {
		return '\\', i
	}
	return s[i], i
}

// splitFieldsAt is splitFieldsEdges with each field's offset in s reported
// beside it: at[i] is where fields[i] began, and openEnd whether the value
// closed on an absorbed delimiter — see splitFieldsOpenEnd.
//
// `read` is what the offsets are for. The last name on its list takes the
// remainder of the *line* from where its own field started — separators and
// all — and a list of fields cannot say where that was. Rebuilding it by
// joining the fields back together is what silently replaced every separator
// in `IFS=: read -r user rest` with a space (#1208), and the offset is the
// only thing that makes the difference recoverable. It is reported from the
// one splitter rather than recomputed beside it, because a second walk of the
// same rule is a second place for it to drift.
func splitFieldsAt(s string, literal, boundary []bool, ifs, space string, ifsSet, keepEdges, escaped bool,
	chars func() (string, bool),
) ([]string, []int, bool) {
	if ifsSet && ifs == "" {
		// Set and empty disables the stage entirely, which is a different
		// state from unset rather than a degree of it.
		if s == "" {
			fields, at := emptyFields(keepEdges)
			return fields, at, false
		}
		return []string{s}, []int{0}, false
	}
	if s == "" {
		fields, at := emptyFields(keepEdges)
		return fields, at, false
	}

	// The escaped form spells "this byte was quoted" as a backslash in front
	// of it, so a byte of it is either a mark or data and a walk that reads
	// every byte as data cannot tell the two apart. See escapedMarks, and
	// #2212 for what reading them as data did here.
	var marks []bool
	if escaped {
		marks = escapedMarks(s)
	}
	// A list boundary is neither data nor an escape mark, whatever byte
	// stands in for it: it is a delimiter the *word* put there, and the one
	// question about it is whether this dialect made it one. See
	// interp/listboundary.go, which is the only caller that passes a mask.
	isBoundary := func(i int) bool { return i < len(boundary) && boundary[i] }
	isMark := func(i int) bool { return i < len(marks) && marks[i] && !isBoundary(i) }
	// A backslash the *value* held is written as a mark of its own rather
	// than as itself, so the byte standing at its position is not the byte
	// the splitter has to test. valueBackslashSeparator is what reads it, and
	// it answers 0 everywhere else. See interp/valuebackslashseparator.go.
	// A NUL is the mark only in the escaped form, and only where no escape
	// stands in front of it: a NUL that is *data* is either in a string that
	// was never escaped — `read`'s line — or behind the escape
	// escapeValueBackslashes writes for it. Reading every NUL as the mark is
	// what kept zsh's default IFS, which holds a NUL, from ever splitting at
	// one in `read` (#5263).
	dataNUL := func(i int) bool {
		return !escaped || (i > 0 && marks != nil && marks[i-1])
	}
	valueBS := func(i int) int {
		if isBoundary(i) || isMark(i) || (i < len(literal) && literal[i]) || dataNUL(i) {
			return 0
		}
		return valueBackslashSeparator(s, i, ifs)
	}
	// valueBSPos is the same position without asking whether it separates:
	// the byte standing there is the *mark* and the character it stands for
	// is a backslash, so the raw IFS test below must never see it.
	//
	// **One shell's default IFS holds the mark's byte.** zsh's is space, tab,
	// newline and NUL, and the mark is NUL — see valueBackslashMark, which
	// calls NUL the only byte no value can hold and is right about values
	// and not about IFS. So `v='a\b'; ${=v}` split at the mark and came
	// back two fields, `a` and `\b`, where the panel is unanimous at one
	// (#5162). valueBackslashSeparator closed the mirror of this — a
	// backslash in IFS not separating — and left this half, because it
	// answers 0 when IFS holds no backslash and the walk then tested the
	// mark as data.
	// isWS below needs no clause of its own, and that is measured rather
	// than assumed: a mutant adding one changed no answer, because the mark's
	// byte is never IFS *whitespace* — ifsSpace takes the whitespace set from
	// IFS and isIFSWhitespace admits only space, tab and newline. The
	// separator test is where the mark has to be read, and that is isSep.
	valueBSPos := func(i int) bool {
		if isBoundary(i) || isMark(i) || (i < len(literal) && literal[i]) || dataNUL(i) {
			return false
		}
		return s[i] == valueBackslashMark
	}
	isWS := func(i int) bool {
		if isBoundary(i) {
			return true
		}
		c := s[i]
		return !isMark(i) && (i >= len(literal) || !literal[i]) &&
			strings.IndexByte(ifs, c) >= 0 && isIFSWhitespace(c, space)
	}
	// How many bytes of a separator begin at each byte of s. Nil is one byte
	// at every byte, which is the reading for a single-byte locale and for an
	// IFS of ASCII — see separatorWidths.
	widths := separatorWidths(s, ifs, marks, chars)
	isSep := func(i int) bool {
		if isBoundary(i) {
			return true
		}
		if isMark(i) || (i < len(literal) && literal[i]) {
			return false
		}
		if valueBSPos(i) {
			// The character is a backslash, so it separates exactly when
			// IFS holds one — and never because IFS holds the mark's byte.
			return valueBS(i) > 0
		}
		if widths != nil {
			return widths[i] > 0
		}
		return strings.IndexByte(ifs, s[i]) >= 0
	}
	// sepWidth is how far past the separator at i the walk moves. A
	// single-byte reading moves one; a character's is the whole character,
	// which is the half separatorWidths exists to supply.
	sepWidth := func(i int) int {
		if w := valueBS(i); w > 0 {
			return w
		}
		if i < len(widths) && widths[i] > 0 {
			return widths[i]
		}
		return 1
	}
	// cutAt is where the field in front of the separator at i ends. A marked
	// separator still separates — a value's backslash quotes for the *match*
	// and never for the split, which the whole panel agrees about — but its
	// mark belongs to the separator and goes with it, rather than staying on
	// the end of the field as a backslash nobody wrote.
	cutAt := func(i int) int {
		if i > 0 && isMark(i-1) {
			return i - 1
		}
		return i
	}

	var out []string
	var at []int
	i := 0
	for !keepEdges && i < len(s) && isWS(i) { // leading IFS whitespace is discarded
		i++
	}
	// openEnd: the value ran out inside a delimiter, so the last thing the
	// walk did was absorb separators rather than write a field. A value that
	// is nothing but a discarded leading run is the same answer reached
	// before the loop — nothing follows the delimiter there either.
	openEnd := i > 0 && i >= len(s)
	for i < len(s) {
		start := i
		for i < len(s) && !isSep(i) {
			i++
		}
		if i >= len(s) {
			out = append(out, s[start:i])
			at = append(at, start)
			openEnd = false
			break
		}
		out = append(out, s[start:cutAt(i)])
		at = append(at, start)
		// One delimiter is: a run of IFS whitespace, at most one
		// non-whitespace separator, and another run of whitespace. Consuming
		// exactly that and then letting the loop read the next field is what
		// makes two adjacent non-whitespace separators produce one empty
		// field rather than two — the bug a hand-rolled version invites.
		for i < len(s) && isWS(i) {
			i++
		}
		if i < len(s) && isSep(i) {
			i += sepWidth(i)
			for i < len(s) && isWS(i) {
				i++
			}
		}
		// A trailing delimiter is absorbed and does not produce a final
		// empty field; a leading one is not, which the loop above already
		// handled by reading an empty field before consuming it. Under
		// keepEdges neither is absorbed, so the field behind the last
		// delimiter is written out here.
		if keepEdges && i >= len(s) {
			out = append(out, "")
			at = append(at, i)
		}
		// Under keepEdges the field behind the delimiter was just written, so
		// the end is not open however the value ran out.
		openEnd = !keepEdges && i >= len(s)
	}
	return out, at, openEnd
}

// emptyFields is what splitting nothing comes to: no field at all, or the one
// empty field the edge-keeping rule leaves behind, with its offset.
func emptyFields(keepEdges bool) ([]string, []int) {
	if keepEdges {
		return []string{""}, []int{0}
	}
	return nil, nil
}

// itoa writes an integer.
//
// It delegates rather than looping by hand, and the hand-written loop is why:
// its condition was `n > 0`, so a negative number produced no digits at all
// and every negative arithmetic result expanded to nothing. `echo $((2-7))`
// printed an empty line in all four dialects, and the corpus had no case with
// a negative result in it to notice.
func itoa(n int) string { return strconv.Itoa(n) }

// specialParam answers the parameters that are not variables.
// specialParam supplies the value of a parameter that is not a variable. The
// caller applies the operators, exactly as it does for a variable — the two
// differ in where the value comes from and in nothing else.
func (r *Runner) specialParam(e *syntax.ParamExpr) (string, bool) {
	switch e.Name {
	case "#":
		return itoa(len(r.params())), true
	case "?":
		// Set only where the dialect has already said so, when a trapped
		// signal ended a substitution earlier in the command. See
		// Semantics.StatusSkipsASubstitutionItsSignalEnded.
		if r.statusPastASignalEndSet {
			return itoa(r.statusPastASignalEnd), true
		}
		// Asked only where a substitution earlier in the command has moved
		// the status, which is the one place the shells disagree. See
		// Semantics.StatusSkipsTheCommandsOwnSubstitutions.
		if r.statusHeldPastASubstitutionSet &&
			r.ask(r.sem().StatusSkipsTheCommandsOwnSubstitutions, "$? after a command substitution in an earlier word") {
			return itoa(r.statusHeldPastASubstitution), true
		}
		return itoa(r.status), true
	case "$":
		// The shell's own process id, and the same inside a subshell: POSIX
		// says `$$` is the *invoking* shell's, which is what makes it usable
		// as a lock name. Nothing here forks for a subshell, so the process
		// id is already the right one.
		return itoa(os.Getpid()), true
	case "!":
		// The recorded pid rather than the current job, and the two are not
		// the same once the job has ended: a finished job is forgotten by
		// the notice that reports it, and `$!` still names the process
		// afterwards in every shell in the panel. See Runner.lastJobPID.
		if !r.lastJobPIDSet {
			// One shell answers with a number nothing ever had. Read
			// without asking, so a preset that has not chosen answers with
			// nothing — which is what the other five do.
			if r.sem().LastBackgroundPid == LastBackgroundPidZero {
				return "0", true
			}
			return "", true
		}
		return itoa(r.lastJobPID), true
	case "0":
		return r.dollarZero()
	case "*", "@":
		// Reached where expandAt declined and one string is what the context
		// wants: a here-document body, which is lexed as double-quoted text
		// and expanded span by span, and an operator's operand — the pattern
		// in `${v%$@}`, say.
		//
		// Which character joins them is the same question the word-level
		// callers ask, and it is asked in one place rather than reimplemented
		// here. `$*` joins on the first character of IFS in every shell in
		// the panel and needs no answer; `$@` is the axis, and this branch
		// had it hardcoded to a space — so `IFS=-; set -- x y; v="Zx-y";
		// echo ${v%$@}` trimmed nothing where zsh and dash trim to `Z`, and
		// a here-document body printed `x y` where they print `x-y`.
		// The spelling comes from the name rather than through starSpelled,
		// which reads the subscript and so reaches expandWord — a chain this
		// function must stay out of, because the arithmetic evaluator calls
		// it while the builtin table is still being built and Go reports the
		// result as an initialization cycle. The name is the whole answer
		// here regardless: a subscripted `${*[1,2]}` is answered by the array
		// path and only reaches this line when it was not an array at all.
		p := r.params()
		return strings.Join(p, r.unsplitJoinSeparator(e.Name == "*", len(p))), true
	}
	if n, ok := positionalIndex(e.Name); ok {
		if n < 0 {
			// Too wide for any list. See positionalIndex. Read as unset,
			// with the warning the dialect gives a read of one.
			r.warnATruncatedPositionRead(e)
			return "", false
		}
		if n == 0 {
			// A digit run worth nothing is `$0`, however it was spelled.
			// Measured 2026-09-15 across the whole panel — bash 5.3, bash
			// 3.2, bash as `sh`, ksh93, dash, zsh and BusyBox ash — `${00}`
			// and `${000}` are all the shell's own name, so the digits are
			// read as a *number* and a leading zero is not part of a name.
			// Unanimous, so it is a fact here rather than an axis.
			//
			// This used to fall through and answer the empty string, which
			// the unbraced spelling could not reach until a dialect read
			// `$00` as one parameter (Dialect.MultiDigitPositional, #2879).
			return r.dollarZero()
		}
		if p := r.params(); n <= len(p) {
			return p[n-1], true
		}
		// Reported as *unset*, not as empty. Saying "set" here made
		// `${1-default}` yield nothing, because the default only fires for a
		// parameter that is not set — and it hid every unset positional from
		// `set -u`, which is what turned this up.
		return "", false
	}
	return "", false
}

// dollarZero answers `$0`, and every all-zero digit run that means it.
//
// A value the frame was given comes first, where the dialect has a way of
// writing one. Then three readings, one per value of Semantics.DollarZeroNames: the shell's own
// name however deep it is, whatever the shell is *inside*, or the nearest
// function spelled with the `function` keyword.
//
// For the second, the innermost call and not the innermost function: a file
// sourced from a function is what `$0` names while it runs, so asking
// r.inFunc would answer with the function around it. For the third it is the
// other way about — a sourced file does not answer and does not hide the
// function that called it — which is why the two have separate walks rather
// than one with a filter on it.
func (r *Runner) dollarZero() (string, bool) {
	// The stack as the frame a script *selected* sees it, which is r.frames
	// whenever nothing is selected. `$0` names the function standing at the
	// selected level in the one dialect that has a selection, and it gets
	// there by asking the ordinary question of a shorter stack rather than
	// by reading the frame's own name — measured, a `name()` frame at the
	// selected level answers with the keyword function below it, exactly as
	// it does with no selection. See interp/frameparams.go.
	frames := r.framesInSelectedFrame()
	if held, ok := r.heldDollarZero(frames); ok {
		// A value this frame was *given*, which answers before any of the
		// three readings and without consulting the axis: a stored `$0` is
		// not a question about where the name comes from, it is a name that
		// was written down. One dialect can write one — see
		// Runner.storeDollarZero and Semantics.ReadNameOperands — and the
		// frame it was written on is the only one that answers with it.
		return held, true
	}
	call, inCall := r.innermostZeroCall(frames)
	keyword, inKeyword := r.innermostKeywordFunction(frames)
	if !inCall && !inKeyword {
		// Nothing on the stack could answer, so the axis is not consulted:
		// a core that refuses every unanswered axis must not refuse `echo
		// $0` in a script that has called nothing, and a startup file is
		// outside all three readings alike.
		return r.shellNameForZero(), true
	}
	switch r.dollarZeroScope() {
	case DollarZeroIsTheInnermostCall:
		if inCall {
			return call, true
		}
	case DollarZeroIsTheInnermostKeywordFunction:
		if inKeyword {
			return keyword, true
		}
	}
	return r.shellNameForZero(), true
}

// shellNameForZero is Runner.Name as `$0` reads it, which is not always
// Runner.Name: a dialect can give the shell a *parameter* that renames it.
//
// Kept apart from Runner.Name rather than written into it, because the two
// are measurably different things. Measured 2026-09-21 on bash 5.3.20, whose
// `BASH_ARGV0` is the parameter in question, in a script that assigns it and
// then runs a command that is not there:
//
//	echo "$0"              ./t.sh
//	BASH_ARGV0=renamed
//	echo "$0"              renamed      -- `$0` moved
//	nosuchcmd              ./t.sh: line 3: nosuchcmd: command not found
//
// The diagnostic still names the file. Writing Runner.Name would have moved
// both, and Runner.name -- which is what a diagnostic prints -- reads
// Runner.Name on the script route deliberately.
//
// Through `-c` the two coincide, because there is no file for the diagnostic
// to name and bash prints `$0` there: the same assignment makes the
// diagnostic say `zzz:`. That column of the measurement is #TBD's, not this
// function's, and it is the reason this is an override rather than a second
// name the whole shell answers to.
func (r *Runner) shellNameForZero() string {
	if r.zeroNameOverride != "" {
		return r.zeroNameOverride
	}
	return r.Name
}

// specialLength answers `${#@}` and `${#*}`.
//
// dash gives the length of the joined string where everything else gives the
// count. Both are plausible numbers and neither errors, which is what makes
// it worth a switch rather than a majority verdict.
func (r *Runner) specialLength() int {
	if r.ask(r.sem().LengthOfSpecialIsCount, "${#@} being the count of parameters") {
		return len(r.params())
	}
	return len(strings.Join(r.params(), " "))
}

// expandRawText expands text the lexer kept raw — a here-document body — by
// lexing it and expanding the spans that come back.
//
// Newlines are preserved, because the text is input to a command rather than
// a word: lexing alone would drop them as token separators.
func (r *Runner) expandRawText(text string) string {
	out, _, _ := r.expandRawSpans(text)
	return out
}

// expandRawSpans is that expansion with the two facts a *boundary* needs: how
// far it got, and whether it got there.
//
// Three results rather than one, and each is read by somebody. The text is
// what every caller wanted. ok is false where a span failed, which is what
// lets a caller stop rather than ask the runner. head is the literal text in
// front of the **first** substitution — what a prompt expansion hands back
// when the pass it is running gives up partway; see expandPromptText, which is
// the only reader of it.
//
// The loop abandons the text at its first failure, which is the rule
// expandWord and wordTextNoSplit already follow and which this one did not:
// measured, a here-document body holding `$((nofunc()))` twice is one
// diagnostic in zsh and was two here, because nothing stopped the walk.
func (r *Runner) expandRawSpans(text string) (out, head string, ok bool) {
	return r.expandRawSpansWith(text, nil)
}

// expandRawSpansWith is that expansion with a hook over each part, for the one
// caller that has to know which bytes a *value* put there.
//
// The hook rather than a second walk, because "which bytes came from a value"
// is only knowable while the spans are being expanded: once the text exists it
// is one string and the question cannot be asked of it. It is called for every
// part in order, with whether the span it came from was literal, and returns
// what to write. See expandArithText, the one caller that passes one.
func (r *Runner) expandRawSpansWith(
	text string,
	hook func(literal bool, part string) string,
) (out, head string, ok bool) {
	// Text read the way a double-quoted string is, which one refusal words
	// differently from the same expansion unquoted. See refusesAListAsAName.
	defer r.readingQuotedText()()
	spans, ok := r.rawSpans(text)
	if !ok {
		return "", "", false
	}
	return r.expandSpansWith(spans, hook, nil, false)
}

// expandSpansWith is that walk over spans somebody else has already read, and
// with a second hook that can hand back a span's text *instead of running it*.
//
// The split exists for one caller and for one reason: an expansion a quotation
// stops must not be performed at all. Deciding that needs the spans before any
// of them has run — the quotation is bytes of a literal span and the expansion
// it holds is the span after it — and a hook called with a result is a hook
// called too late, because running the substitution *is* the side effect. See
// Runner.expandArithText and Semantics.WrittenSubscriptQuotationStopsItsExpansion.
//
// raw is indexed by span so that a caller can answer from the positions it
// worked the protection out from; nil means nothing is protected, which is
// every caller but that one.
//
// plain says a parameter expansion plainArithSpan can read is read that way
// rather than through expandSpan, which is that caller's too: its spans are
// an arithmetic expression's, which nothing splits or matches.
func (r *Runner) expandSpansWith(
	spans []syntax.Span,
	hook func(literal bool, part string) string,
	raw func(i int) (string, bool),
	plain bool,
) (out, head string, ok bool) {
	var b, h strings.Builder
	// Whether an expansion had already failed before this text, which is not
	// this text's doing — the same comparison expandWord makes, and for the
	// same reason.
	failed := r.expandErr
	stopped := func() bool { return (r.expandErr && !failed) || r.ctl == controlExit }
	// literal is whether everything so far has been literal text, which is
	// what head is accumulating: the first substitution closes it, whether
	// that substitution succeeds or not.
	literal := true
	// The lexer leaves an expansion's inside raw, so parseSpans fills it in —
	// the same handoff a word goes through. splitNever: a here-document's
	// body is one blob of input rather than fields, in every shell in the
	// panel, so the splitting axis has nothing to ask.
	for i, s := range spans {
		if stopped() {
			return b.String(), h.String(), false
		}
		if raw != nil {
			if text, protected := raw(i); protected {
				b.WriteString(text)
				literal = false
				continue
			}
		}
		// head is false, and it is the belt to the quoting's braces: a
		// here-document's spans are marked double-quoted — which is what
		// stops the body being split — so `${~t}` in one is suppressed by
		// the quoting before the head is consulted. Measured, a `${~t}` in a
		// body is the value unchanged, and a mutant passing true here is
		// unobservable for that reason.
		part, read := "", false
		if plain && s.Kind == syntax.ParamExp {
			part, read = r.plainArithSpan(&spans[i])
		}
		if !read {
			part, _ = r.expandSpan(s, splitNever, false)
			// expandSpan marks a literal's metacharacters for the glob
			// stage, and a here-document has no glob stage — the text is
			// input, not a pattern. Without this a backslash in the body
			// came out doubled.
			part = globUnescape(part)
		}
		if hook != nil {
			part = hook(s.Kind == syntax.Literal, part)
		}
		b.WriteString(part)
		switch {
		case !literal:
		case s.Kind == syntax.Literal:
			h.WriteString(part)
		default:
			literal = false
		}
	}
	return b.String(), h.String(), !stopped()
}

// rawSpans reads raw text back into spans, refusing text that ran out inside
// an expansion instead of handing back a span nobody wrote.
//
// The refusal is the point. A `${` with no closing brace comes back from the
// lexer as a parameter expansion whose name is whatever followed it, so a
// caller that ignored the error answered the *rest of the text* and status 0
// where every shell in the panel abandons the line — `x${` re-read through
// the evaluate flag printed `x`, and a here-document body holding one printed
// its body. Where the dialect happens to refuse an empty name that came out
// looking correct, which is worse: two columns right by accident and the
// third silently wrong (#1653).
//
// A parse failure here is an expansion failure, reported and marked the same
// way the arithmetic reader's is, because it is the same kind of thing: text
// that could only be read once it had been produced.
func (r *Runner) rawSpans(text string) ([]syntax.Span, bool) {
	return r.rawSpansRead(text, syntax.HeredocSpans)
}

// arithSpans is rawSpans for the text of an arithmetic expression, which is
// read by different rules in one place: a backslash inside brackets keeps
// both of its bytes, because the subscript it is in will be read a second
// time. See syntax.ArithTextSpans for the rows that measure it.
//
// Read once per text and grammar: see interp/arithspancache.go. The nodes
// are every parameter expansion in the spans where they are the cache's and
// will be handed out again, and nil where they are this read's alone.
func (r *Runner) arithSpans(text string) ([]syntax.Span, []*syntax.ParamExpr, bool) {
	return r.cachedArithSpans(text)
}

func (r *Runner) rawSpansRead(
	text string,
	read func(string, syntax.Dialect) ([]syntax.Span, error),
) ([]syntax.Span, bool) {
	spans, err := read(text, r.dialect())
	if err != nil {
		r.reportRawTextRefusal(err)
		r.expandErr = true
		return nil, false
	}
	return r.parseSpans(spans), true
}

// reportRawTextRefusal writes that refusal, located the way the dialect
// locates anything else it found in a body it read at expansion time.
//
// A here-document body is such a body, and the text in it is numbered from
// the body's own first line — so a `$( … )` written there that never closes
// was reported at the line of the *command* the redirection belongs to, with
// nothing saying it came out of a body at all. Measured 2026-09-22 on bash
// 5.3.20, an `echo … <<EOF` on line 2 of a script whose body line 3 holds
// `$(cat 10`:
//
//	bash 5.3.20  s.sh: command substitution: line 4: unexpected EOF while
//	             looking for matching `)'
//	before       s.sh: line 2: unexpected EOF while looking for matching `)'
//
// Line 4 rather than 3 by the convention every unterminated construct
// follows: the input ran out on the line after the body's last. See
// Runner.substFailureRoute, which is where a body that *parses into a tree*
// and then refuses already gets the same two answers.
func (r *Runner) reportRawTextRefusal(err error) {
	d := r.diag()
	failure := d.ParseFailure(err)
	if se, ok := errors.AsType[*syntax.Error](err); ok && se.BraceRanOutInTheName && d.RawTextBraceRanOutInTheName != "" {
		failure = d.RawTextBraceRanOutInTheName
	}
	if !r.inBodyReadAtExpansion {
		r.diagf("%s\n", failure)
		return
	}
	if se, ok := errors.AsType[*syntax.Error](err); ok && r.inHeredocBody && se.BraceParamFormUnclosed {
		// A parameter expansion that never closed is the expansion's own
		// refusal rather than a sub-parse of the body, so it is located at
		// the command's line and says nothing about a substitution. See
		// Diagnostics.HeredocBraceRanOutInTheName (#5379).
		custom := d.HeredocBraceUnclosed
		if se.BraceRanOutInTheName {
			custom = d.HeredocBraceRanOutInTheName
		}
		if custom != "" {
			failure = Wording(custom, "", r.heredocBodyText)
		}
		r.diagf("%s\n", failure)
		return
	}
	was := r.line
	if r.expansionBodyLine > 0 {
		if at := d.ParseFailureLine(err); at > 0 {
			r.line = r.expansionBodyLine + at - 1
		}
	}
	r.errf("%s", r.diagLineNamed(r.substFailureRoute(syntax.Span{}), "%s\n", failure))
	r.line = was
}

// parseSpans fills in the parsed form of any expansion the lexer left raw,
// which the parser normally does when it builds a word.
func (r *Runner) parseSpans(spans []syntax.Span) []syntax.Span {
	out := make([]syntax.Span, len(spans))
	copy(out, spans)
	p := syntax.NewParser("", r.dialect())
	for i := range out {
		switch {
		case out[i].Kind == syntax.ParamExp && out[i].Param == nil:
			out[i].Param = p.ParseParamExpFor(out[i].Value, out[i].Pos)
		case out[i].Kind == syntax.ArithSubst && out[i].Arith == nil:
			// Left nil on purpose: an expression with an expansion in it is
			// read when it is evaluated, which is where expandSpan does it.
		}
	}
	return out
}

// expandTilde replaces a leading `~` with the home directory.
//
// Only unquoted, only at the start of a word, and only up to the first slash:
// `echo ~` expands, `echo "~"` does not, and `echo a~` does not because the
// tilde is not where a word begins.
//
// An assignment's value is also a tilde context, which is what makes
// `PATH=~/bin` work — and it comes for free here, because the parser gives an
// assignment's value its own word.
// opensWithAnEquals is expandEquals' first question: whether the word begins
// with an unquoted literal `=`. Every other word comes back from expandEquals
// untouched, so a caller that has a dearer question to ask first (whether the
// word holds braces, in simpleCommand) asks this one before it and spends
// nothing on the words that cannot move — which is nearly all of them (#6496).
func opensWithAnEquals(w *syntax.Word) bool {
	if len(w.Spans) == 0 {
		return false
	}
	s := &w.Spans[0]
	return s.Kind == syntax.Literal && s.Quoting == syntax.Unquoted && strings.HasPrefix(s.Value, "=")
}

// expandEquals replaces `=cmd` with the path of cmd, which zsh alone does.
//
// It sits beside expandTilde because it is the same kind of thing and zsh
// groups them together: both rewrite the head of an unquoted word into a
// filename before anything else looks at it. Quoting removes it, and so does
// anything other than `=` in first position — `a=b` is an assignment and stays
// one.
//
// The word it is given is never written: the rewrite is made on a copy, which
// is returned, and the word itself comes back where nothing moved. The word
// belongs to the parsed program, and a function body is expanded again on its
// next call — writing the path into the tree kept the first call's answer
// after PATH changed, and `functions` then listed the path rather than the
// `=cmd` the script wrote (#6433). The tilde passes learned the same thing in
// #5155; see spansCopiedForTildes.
func (r *Runner) expandEquals(w *syntax.Word) *syntax.Word {
	if !opensWithAnEquals(w) {
		return w
	}
	s := &w.Spans[0]
	// The head is every unquoted literal span in a row, not only the first:
	// a brace product arrives as the text before the braces and the text
	// they made, so `={ls,}` makes `=` and `ls` as two spans of one word,
	// and zsh 5.9.2 writes `/bin/ls =` for it (#5155).
	text, n := s.Value, 1
	for n < len(w.Spans) && w.Spans[n].Kind == syntax.Literal && w.Spans[n].Quoting == syntax.Unquoted {
		text += w.Spans[n].Value
		n++
	}
	if len(text) == 1 {
		return w
	}
	if !r.ask(r.sem().EqualsExpansion, "`=cmd` expanding to a path") {
		return w
	}
	path, ok := r.equalsPath(text[1:])
	if !ok {
		return w
	}
	c := *w
	c.Spans = slices.Clone(w.Spans)
	c.Spans[0].Value = path
	for i := 1; i < n; i++ {
		c.Spans[i].Value = ""
	}
	return &c
}

// equalsPath is the lookup behind `=cmd`, in the one place both roads reach
// it: the word road above and the assignment value's, which is
// interp/assignvalueequals.go. A second copy of the failure wording is how
// the two would come to report a missing command differently.
func (r *Runner) equalsPath(name string) (string, bool) {
	// The script's PATH, like every other lookup here.
	path, err := r.lookPath(name)
	if err != nil && r.sem().GlobNoMatchIsError == No {
		// With `nomatch` off the word is left as it was written, as an
		// unmatched pattern is: measured 2026-10-02 on zsh 5.9.2, `unsetopt
		// nomatch; print =nosuchxyz` writes `=nosuchxyz` and carries on
		// (#5155).
		return "", false
	}
	if err != nil {
		// zsh reports the name without a colon and abandons the script,
		// which is what any failed expansion does here.
		r.diagf("%s\n", Wording(r.diag().EqualsNotFound, "%s not found", name))
		r.expandErr = true
		return "", false
	}
	return path, true
}

// expandTilde expands the tilde prefix at the head of an ordinary word, whose
// set of closing bytes is an **axis**: see
// Semantics.TildeColonEndsAnOrdinaryWordsPrefix, and wordTildeHead, which is
// where the two readings are compared so the axis is asked only where they part.
func (r *Runner) expandTilde(w *syntax.Word) {
	r.expandTildeLen(w)
}

// expandTildeLen is expandTilde reporting how many bytes the expansion wrote
// at the front of the word, and 0 where it wrote none.
func (r *Runner) expandTildeLen(w *syntax.Word) int {
	return r.expandTildeLenThrough(w, false)
}

// expandTildeLenThrough is expandTildeLen for a caller that resolves a prefix
// running through a quote or an expansion once the word is expanded: with
// mark, such a prefix is marked, and reported as 0 bytes written. See
// tildeThroughMark.
func (r *Runner) expandTildeLenThrough(w *syntax.Word, mark bool) int {
	if !tildeOpensTheWord(w) {
		return 0
	}
	h := r.wordTildeHead(w.Spans)
	if r.refuseTilde(h.miss) {
		return 0
	}
	if mark && h.through {
		h.markThrough(w.Spans, 0, tildeThroughMark)
		return 0
	}
	h.apply(w.Spans, 0)
	if !h.moved {
		return 0
	}
	return len(h.dir)
}

// expandTildeIn is expandTilde with the closing bytes named, for the road that
// does not ask: an assignment's value, where a colon closes a tilde prefix as
// surely as a slash does. Unanimous across the panel — `foo=~:x` is the home
// directory and a colon in all seven columns, and this shell left the `~` as
// written because it looked for a slash and found none (#4156).
// expandTildeInThrough is expandTildeIn marking a prefix that runs through a
// quote or an expansion, for an assignment's value, whose caller resolves it.
func (r *Runner) expandTildeInThrough(w *syntax.Word, ends string) {
	if !tildeOpensTheWord(w) {
		return
	}
	h := r.tildeHead(w.Spans, 0, ends)
	if r.refuseTilde(h.miss) {
		return
	}
	if h.through {
		h.markThrough(w.Spans, 0, tildeThroughColonMark)
		return
	}
	h.apply(w.Spans, 0)
}

func (r *Runner) expandTildeIn(w *syntax.Word, ends string) {
	if !tildeOpensTheWord(w) {
		return
	}
	h := r.tildeHead(w.Spans, 0, ends)
	if r.refuseTilde(h.miss) {
		return
	}
	h.apply(w.Spans, 0)
}

// tildeOpensTheWord reports whether the word begins with a `~` that is written
// plainly, which every road asks before any of them reads a prefix.
func tildeOpensTheWord(w *syntax.Word) bool {
	if len(w.Spans) == 0 {
		return false
	}
	s := w.Spans[0]
	return s.Kind == syntax.Literal && s.Quoting == syntax.Unquoted &&
		strings.HasPrefix(s.Value, "~")
}

// tildeHead is what expanding a tilde prefix at the head of a word came to:
// the text it becomes, and how far into the word's spans the prefix reached.
//
// The **word's** spans and not the first one's, which is the whole reason this
// is a value rather than a rewritten string. A prefix runs across a span
// boundary wherever brace expansion put one there — `~{a,b}` is the two words
// `[~][a]` and `[~][b]`, and the prefix is `~a`, a user nobody has. Reading
// only the first span made it the bare `~` and answered the home directory
// with a letter on the end, where zsh refuses the user and ksh93 keeps the
// characters (found beside #4200, folded in here because it is this function's
// bug rather than a second one).
type tildeHead struct {
	// dir is what the prefix expanded to, and moved says it expanded at all.
	dir   string
	moved bool
	// span and off are where the prefix ended: the index of the span holding
	// the byte that closed it, and that byte's offset in the span. With no
	// closing byte they name the end of the last span the prefix reached.
	span, off int
	// miss is a name the dialect refuses, which is reported only once the
	// reading it belongs to is the one taken. See tildeMiss.
	miss tildeMiss
	// through is a prefix that runs on through a quote or an expansion, in
	// the dialect that reads it so: the name is what the word comes to. See
	// tildeThroughMark.
	through bool
	// written says the name ends only at a closing byte the word writes,
	// which is at endSpan/endOff, or nowhere where endSpan is negative. See
	// writtenTildeHead.
	written         bool
	endSpan, endOff int
}

// writtenTildeHead is the through prefix in the dialect whose name ends only
// at a closing byte the word writes: bare, or inside single or double quotes,
// but not one an expansion produces or a backslash quotes. A backslash-quoted
// `/` or `-` in the prefix leaves the word as written. See
// Semantics.TildeNameEndsOnlyAtAWrittenSlash.
func (r *Runner) writtenTildeHead(spans []syntax.Span, start int, ends string) tildeHead {
	if r.tildeColonReach() == TildeColonAlwaysEndsAPrefix && !strings.Contains(ends, ":") {
		ends += ":"
	}
	h := tildeHead{through: true, written: true, endSpan: -1}
	for i, s := range spans {
		if s.Kind != syntax.Literal {
			continue
		}
		v := s.Value
		from := 0
		if i == 0 {
			from = start + 1
		}
		if s.Quoting == syntax.BackslashQuoted {
			if v == "/" || v == "-" {
				return tildeHead{}
			}
			continue
		}
		if j := strings.IndexAny(v[from:], ends); j >= 0 {
			h.endSpan, h.endOff = i, from+j
			return h
		}
	}
	return h
}

// markThrough puts tildeThroughMark (or its colon twin) in front of the tilde
// a through prefix opens at start, for the caller that resolves it once the
// word is expanded.
func (h tildeHead) markThrough(spans []syntax.Span, start int, mark string) {
	if !h.through {
		return
	}
	if h.written {
		// The name ends where the word writes its end, not wherever its
		// text does. See writtenTildeHead.
		mark = tildeThroughWrittenMark
		if h.endSpan >= 0 {
			v := spans[h.endSpan].Value
			spans[h.endSpan].Value = v[:h.endOff] + tildeThroughEndMark + v[h.endOff:]
		}
	}
	spans[0].Value = spans[0].Value[:start] + mark + spans[0].Value[start:]
}

// same reports whether two readings of one word's prefix came to the same
// thing, which is what says an axis between them has nothing to decide.
func (h tildeHead) same(o tildeHead) bool {
	return h.moved == o.moved && h.dir == o.dir && h.span == o.span && h.off == o.off
}

// apply writes the reading back into the word, replacing the text the prefix
// occupied from start in the first span through span/off.
//
// A span the prefix consumed whole is left holding nothing rather than being
// removed: an unquoted literal with no text reaches no field and no separator,
// and removing one would move every index anything else in this pass is
// holding.
func (h tildeHead) apply(spans []syntax.Span, start int) {
	if !h.moved {
		return
	}
	if h.span == 0 {
		spans[0].Value = spans[0].Value[:start] + h.dir + spans[0].Value[h.off:]
		return
	}
	spans[0].Value = spans[0].Value[:start] + h.dir
	for i := 1; i < h.span; i++ {
		spans[i].Value = ""
	}
	spans[h.span].Value = spans[h.span].Value[h.off:]
}

// wordTildeHead reads an ordinary word's leading tilde prefix, asking the axis
// only where the two sets of closing bytes come to different words.
//
// Both readings are run and compared rather than the axis being consulted
// first, because `~/m:x`, `~chet:x` and every `~/…` anybody writes is the same
// word under either set — a question whose two answers are the same answer must
// not be the thing that refuses a script. See
// Semantics.TildeColonEndsAnOrdinaryWordsPrefix.
func (r *Runner) wordTildeHead(spans []syntax.Span) tildeHead {
	slash := r.tildeHead(spans, 0, tildeEndsAtASlash)
	if !strings.ContainsRune(tildeColonReachable(spans), ':') {
		// No colon stands in the plain run in front of the first slash, so the
		// second set has nothing to close on. Equivalent to running it and
		// comparing, and it keeps the ordinary `~/…` off both the second read
		// and the axis.
		return slash
	}
	colon := r.tildeHead(spans, 0, tildeEndsAtASlashOrColon)
	if slash.same(colon) {
		return slash
	}
	switch r.tildeColonReach() {
	case TildeColonAlwaysEndsAPrefix:
		return colon
	case TildeColonEndsAPrefixInAPlainWord:
		// bash applies it only to a word written plainly the whole way, and a
		// quote or a backslash anywhere past the tilde turns it off — an
		// expansion does not. See the axis for the rows.
		if wordIsUnquotedThroughout(spans) {
			return colon
		}
	}
	return slash
}

// tildeColonReachable is the plain text a tilde prefix could reach in front of
// its first slash, which is where a colon would have to stand to matter.
func tildeColonReachable(spans []syntax.Span) string {
	var b strings.Builder
	for i, s := range spans {
		v := s.Value
		if i > 0 && (s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted) {
			break
		}
		if j := strings.IndexByte(v, '/'); j >= 0 {
			b.WriteString(v[:j])
			break
		}
		b.WriteString(v)
	}
	return b.String()
}

// wordIsUnquotedThroughout reports whether nothing in the word is quoted or
// escaped. An expansion is not quoting, which is measured: see the axis.
func wordIsUnquotedThroughout(spans []syntax.Span) bool {
	for _, s := range spans {
		if s.Quoting != syntax.Unquoted {
			return false
		}
	}
	return true
}

// tildeHead reads the tilde prefix opening at start in the first span, under
// one set of closing bytes.
//
// The prefix is gathered across the word's leading run of plain unquoted
// literal text, for the reason tildeHead's own comment gives. Where it runs off
// that run into something that is not plain text the prefix never ended, and
// Semantics.TildePrefixStopsAtAQuoteOrAnExpansion decides the word.
func (r *Runner) tildeHead(spans []syntax.Span, start int, ends string) tildeHead {
	if len(spans) == 0 || start > len(spans[0].Value) ||
		!strings.HasPrefix(spans[0].Value[start:], "~") {
		return tildeHead{}
	}
	var b strings.Builder
	span, off, ran := 0, 0, true
	for i, s := range spans {
		v := s.Value
		if i == 0 {
			v = v[start:]
		} else if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted {
			// The prefix never ended: it ran into a quote or an expansion.
			// `ran` is set here rather than left standing from before the
			// loop, because a span the prefix crossed plainly has already
			// cleared it — which is how the first draft of this answered
			// `~"x"` with the home directory and an `x` on the end.
			span, off, ran = i, 0, true
			break
		}
		if j := strings.IndexAny(v, ends); j >= 0 {
			b.WriteString(v[:j])
			span, off, ran = i, j, false
			if i == 0 {
				off += start
			}
			break
		}
		b.WriteString(v)
		// The word running out closes the prefix just as a closing byte does.
		span, off, ran = i, len(s.Value), false
	}
	if ran && r.ask(r.sem().TildePrefixStopsAtAQuoteOrAnExpansion,
		"a tilde prefix carrying a quote or an expansion") {
		return tildeHead{}
	}
	if r.unspecified {
		return tildeHead{}
	}
	if ran {
		// The name runs on through the quote or the expansion, so it is
		// read once the word has been expanded. See tildeThroughMark.
		if r.sem().TildeNameEndsOnlyAtAWrittenSlash != Yes {
			return tildeHead{through: true}
		}
		return r.writtenTildeHead(spans, start, ends)
	}
	// The rest of the word, for a warning that quotes it; see tildeWarnTail.
	r.tildeWarnTail = plainTextFrom(spans, span, off)
	dir, _, ok, miss := r.tildeSplit(b.String())
	r.tildeWarnTail = ""
	if !ok {
		return tildeHead{miss: miss}
	}
	return tildeHead{dir: dir, moved: true, span: span, off: off}
}

// tildeEndsAtASlash and tildeEndsAtASlashOrColon are the two sets of bytes
// that close a tilde prefix.
//
// A colon closes one only inside an assignment's value, which is the same
// place a colon *opens* one — `PATH=~:~/bin` is two homes in all six columns,
// and `echo ~:x` is the characters as written in all six. So the two roads
// pass the set they are on rather than the expansion carrying one rule and
// hoping.
const (
	tildeEndsAtASlash        = "/"
	tildeEndsAtASlashOrColon = "/:"
)

// tildeDirVar resolves `~+` and `~-`, in the dialects that have them.
func (r *Runner) tildeDirVar(name string) (string, bool) {
	if !r.ask(r.sem().TildePlusMinusExpands, "`~+` and `~-` expanding to the directories") {
		return "", false
	}
	if name == "-" {
		// The same place `cd -` goes, which is the parameter except in the
		// dialect that keeps a record of its own.
		if v := r.previousDirectory(); v != "" {
			return v, true
		}
		return "", false
	}
	v, ok := r.getVar("PWD")
	if !ok || v == "" {
		return "", false
	}
	return v, true
}

// escapeAll marks every field's metacharacters as literal, for the fields
// that reach pathname expansion without having gone through expandSpan.
func (r *Runner) escapeAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = r.globEscape(s)
	}
	return out
}

// paramErrorWord is what `${x?}` complains with.
//
// The word given, if there is one — `${x?custom}` says `x: custom` in every
// shell in the panel. Without one there is a default, and the default is
// where they part company. Plain `?` is unanimous: the parameter is not set.
// `:?` is four answers, because it covers two cases at once and each shell
// decides differently how to say so — two of them have a phrase covering
// both, one says only "not set" either way, and one tells them apart.
func (r *Runner) paramErrorWord(e *syntax.ParamExpr, set bool) string {
	if w := r.diagnosticWordText(e.Arg); w != "" {
		return w
	}
	const notSet = "parameter not set"
	if !e.Colon {
		return notSet
	}
	if r.bareSubscriptSecondReadRefuses(e) {
		// Refused for the second read and not for an empty value, so the
		// colon form says what the colon-less one does: measured 2026-12-25
		// on ksh93u+, `x=(a b c); i=0; : ${x[i++]:?}` is
		// `x[i++]: parameter not set` over elements that are all set.
		set = false
	} else if !set && r.errorOperatorAimMisses(e) {
		// The element the brackets reached is one the colon-less form would
		// call set, so the colon form calls it null. See
		// errorOperatorAimMisses (#7652).
		set = true
	}
	d := r.diag()
	// Whether an empty positional list counts as set is the axis
	// PositionalListWithNoneIsSet, and it reaches the *wording* of a colon
	// form as well as the firing of a colon-less one: `set --; ${@:?}` says
	// `parameter not set` in the column that calls the list unset and names
	// the null in the columns that do not.
	//
	// Read rather than asked, which is the split unsetBlanksInPlace makes
	// for the same reason: the colon form fires either way, so there is no
	// behavior to refuse — only which of a dialect's own two sentences it
	// picks, and a vector with no dialect has neither.
	if e.Name == "@" || e.Name == "*" {
		if e.Subscript() == nil && len(r.params()) == 0 {
			set = r.sem().PositionalListWithNoneIsSet == Yes
		}
	}
	if set && d.ParamNull != "" {
		// There and empty, which one dialect distinguishes from absent.
		return d.ParamNull
	}
	if d.ParamNullOrNotSet != "" {
		return d.ParamNullOrNotSet
	}
	return notSet
}

// checkNounset reports an unset parameter under `set -u`.
//
// Only where the expansion would actually *use* the value. `${x:-d}` and
// `${x-d}` supply one, `${x+d}` asks whether it is set, and `${x:?m}` reports
// in its own words — none of those is an error, and all four shells agree.
func (r *Runner) checkNounset(e *syntax.ParamExpr) {
	if !r.nounset {
		return
	}
	if r.arithNounsetNamedTheParameter {
		// The same option has already refused a name an expression inside
		// this expansion read — a reference aimed at `a[b]`, a subscript —
		// and the shell is already stopping. A second sentence about the
		// parameter the brackets were attached to would be the first one's
		// aftermath, and it names the one name in the line that is perfectly
		// well defined. See Runner.arithNounsetRefusal.
		return
	}
	switch e.Op {
	case syntax.ParamDefault, syntax.ParamAssign, syntax.ParamAlternate, syntax.ParamError:
		return
	case syntax.ParamAssignAlways:
		// The always-assign operator never reads the value, so there is
		// nothing for `set -u` to be about. Measured 2026-09-07 on zsh
		// 5.9.2, the only shell with the construct: `setopt nounset; unset
		// v; ${v::=new}` is `new` at status 0.
		return
	}
	if e.Indirect {
		// The parameter this refusal is about is the whole `!name`, so none
		// of the three name tests below applies to it: the sigil is the `!`
		// and not the `$` a positional gets, and an *outer* name that happens
		// to be `@` or `1` says nothing about what the indirection resolved
		// to. Measured, `set -u; q=1; ${!q}` with no positional parameters is
		// `!q: unbound variable` in both bash columns — the written name,
		// under the indirection's own sigil (#3214).
		r.fatalUnsetParameter(Wording(r.diag().UnboundVariable, "%s: parameter not set", r.unboundSubject(e)))
		return
	}
	switch e.Name {
	case "@", "*":
		// No parameters is not the same as unset: `"$@"` with none is empty
		// and quiet in all four.
		return
	}
	if isPositional(e.Name) && !r.ask(r.sem().UnsetPositionalIsAllowed, "an unset positional parameter under set -u") {
		// ksh93 alone lets `$1` be empty here. bash writes the `$` back for
		// a positional and not for a name, which is why the wording is its
		// own field rather than a decoration applied here.
		r.fatalUnsetParameter(r.unboundSigilWording(e, e.Name))
		return
	}
	if e.Name == "!" {
		// `$!` before any background command, where the dialect calls that
		// unset — see LastBackgroundPidPolicy, which is what decides both
		// whether this is reached at all and whether it stops the script.
		// One column reads the parameter as unset and is still quiet here,
		// so the refusal is the policy's second answer rather than a
		// consequence of its first. The sigil is written back by the same
		// shell and the same rule as for a positional, so it is the same
		// field: `$!: unbound variable` against `!: parameter not set`.
		//
		// Not through UnsetPositionalIsAllowed. That axis is ksh93 letting an
		// argument it was not given be empty, and zsh refuses `$1` while
		// leaving `$!` alone — so the pair splits the panel differently and
		// asking it here would be asking the wrong question.
		if r.lastBackgroundPidRefusedUnderNounset() {
			r.fatalUnsetParameter(r.unboundSigilWording(e, e.Name))
		}
		return
	}
	if !isPositional(e.Name) {
		r.fatalUnsetParameter(Wording(r.diag().UnboundVariable, "%s: parameter not set", r.unboundSubject(e)))
	}
}

// unboundSubject is the parameter as the `set -u` refusal names it, which is
// its name except where a bare *array* name was read and the element the bare
// form means is the one that is gone.
//
// Measured 2026-09-15 under `env -i PATH=/usr/bin:/bin`, with
// `a=(x y z); unset "a[0]"; set -u; echo "[$a]"`:
//
//	ksh93u+     a[0]: parameter not set
//	bash 5.3    a: unbound variable
//
// so the two columns that refuse it part over the subject and not over the
// refusal. zsh is a third answer and not a disagreement about this: there the
// `unset "a[0]"` is itself refused, so `$a` is still the whole array.
//
// The element is named only where the array is still *there* — the name holds
// one and the bare read found nothing at it — which is what keeps `unset a`
// naming `a` in the same column.
func (r *Runner) unboundSubject(e *syntax.ParamExpr) string {
	if r.unboundByIndirection != nil {
		return *r.unboundByIndirection
	}
	if e.Inner != nil {
		return e.Name
	}
	if e.Index != nil {
		// A subscript that was *written* is written back, brackets and all,
		// in every column that has arrays: measured 2026-09-15,
		// `a=(x y z); set -u; echo "${a[9]}"` is `a[9]: unbound variable` in
		// bash 5.3 and `a[9]: parameter not set` in ksh93u+ and zsh 5.9.2.
		// This named the bare `a` for all three, which reads as a refusal
		// about the array rather than about the element.
		//
		// An indirection writes the `!` back in front of all of it —
		// `${!a[9]}` is `!a[9]: unbound variable` in bash 5.3 and in bash
		// 3.2 alike — so it is the same subject under a sigil, and
		// indirectSubject is where the sigil is decided. This used to answer
		// the bare `a`, which reads as a refusal about the array and names
		// neither the indirection nor the element (#3214). bash 5.3's
		// `nope: invalid indirect expansion` for an unset *outer* name is a
		// different sentence and is still #2891's.
		//
		// A whole-array subscript is a question of its own — `${nope[@]}` is
		// refused by zsh 5.9.2 and by bash 3.2.57 and passed over in silence
		// by bash 5.3 and ksh93u+ — and **whether** it is refused is
		// Semantics.UnsetNameWithAWholeArraySubscriptIsRefused, asked at
		// Runner.checkNounsetWholeArray so that this is not what decides it.
		// What the two columns that do refuse write is the brackets, exactly
		// as for an element: measured 2026-09-18 under `set -u` from a script
		// file, `${nope[@]}` is `nope[@]: parameter not set` in zsh 5.9.2 and
		// `nope[@]: unbound variable` in bash 3.2.57 (#2980).
		//
		// Not under an indirection, where the same two columns say nothing at
		// all: `${!nope[@]}` is empty at status 0 in bash 5.3.20 and in bash
		// 3.2.57 alike, so there is no sentence to name a subject in and the
		// bare name is what the other readers of this function are left with.
		if r.wholeArrayIndex(e) {
			if e.Indirect {
				return e.Name
			}
			return e.Name + "[" + r.unboundSubscript(e) + "]"
		}
		if e.Indirect {
			return r.indirectSubject(e)
		}
		return e.Name + "[" + r.unboundSubscript(e) + "]"
	}
	if e.Indirect {
		// An indirection with no subscript of its own, which is the common
		// spelling: the `!` is written back here for the same reason it is
		// written back above.
		return r.indirectSubject(e)
	}
	if !r.diag().UnboundBareArrayNamesElementZero {
		return e.Name
	}
	if _, ok := r.arrayElems(e.Name); ok {
		return e.Name + "[0]"
	}
	return e.Name
}

// unboundSubscript is the subscript as the `set -u` refusal writes it back:
// the text that was typed, or what that text came to in the column that
// answers with the value instead. See
// Diagnostics.UnboundElementNamesTheSubscriptsValue, which holds the
// measurement and the one shape it does not reach.
//
// The written text is preferred where the dialect wants it because it costs
// nothing — syntax.ParamExpr.IndexText is the source, kept for exactly this —
// where expanding the brackets again would run a command substitution written
// in them a second time.
func (r *Runner) unboundSubscript(e *syntax.ParamExpr) string {
	if !r.diag().UnboundElementNamesTheSubscriptsValue && e.IndexText != "" {
		return e.IndexText
	}
	return r.subscriptAsWritten(e.Subscript())
}

// checkNounsetElement reports a subscript that named no element under
// `set -u`, which the list path never asked and the scalar path never reaches
// for a plain `${a[i]}`.
//
// Measured 2026-09-15 under `env -i PATH=/usr/bin:/bin`, with `set -u` and
// every column that has arrays refusing every row:
//
//	a=(x y z); echo "${a[9]}"               a past-the-end index
//	echo "${nope[1]}"                       a name holding nothing at all
//	typeset -A m; m[k]=v; echo "${m[q]}"    a key the table does not have
//
// bash 5.3 says `unbound variable` and ksh93u+ and zsh 5.9.2 say `parameter
// not set`, which is Diagnostics.UnboundVariable and already answered. So the
// refusal itself is unanimous and needs no axis of its own. We answered every
// row with an empty string at status 0 — the outcome nothing downstream can
// tell from a real element (#2911).
//
// `unset "a[1]"` is not a fourth answer. zsh leaves the element in place and
// empty rather than removing it, which this shell already does, so the
// element is set there and the column is quiet for the shell's own reason.
//
// Three things are not this refusal, and each is a way it could have been
// made too wide:
//
//   - a whole-array subscript. `${a[@]}` on an empty array is no fields
//     rather than an unset parameter, and a `for` loop over one runs zero
//     times in every column. A name that holds *nothing* is a question of
//     its own and not this one: `${nope[@]}` is refused by zsh 5.9.2 and by
//     bash 3.2.57, and quiet in bash 5.3 and ksh93u+.
//   - a subscript on a name holding one *string*, where the dialect reads
//     the brackets as characters. A character past the end of a string is
//     empty rather than missing — measured, `v=x; echo "${v[5]}"` is empty
//     at 0 in zsh 5.9.2 and `v[5]: unbound variable` in bash 5.3 — so that
//     split is Semantics.ScalarSubscriptIsACharacter and not a second axis.
//
// An indirection needs no clause of its own and must not have one: `${!a[9]}`
// is refused by the scalar path's own check long before this is reached, so a
// guard here would be a dead one. What the *subject* does with it is
// unboundSubject's, and it is live there.
//
//   - a subscript the shell already refused to read. `${a[b c]}` and `${a[]}`
//     have each written their own complaint and given up the word, and a
//     second sentence about an element nobody could name would be this check
//     reporting the first one's aftermath. That is r.expandErr beside
//     r.ctl, the same pair a simple command reads to know its own word list
//     failed — a refusal reported here reaches only one of the two.
func (r *Runner) checkNounsetElement(e *syntax.ParamExpr, elems []string) {
	if !r.nounset || elems != nil || e.Index == nil || e.Inner != nil {
		return
	}
	if r.expandErr || r.ctl == controlExit {
		return
	}
	if r.subscriptYieldsAList(e) || r.subscriptReadsCharacters(e) {
		return
	}
	r.checkNounset(e)
}

// subscriptReadsCharacters reports whether the brackets on this name are read
// as a position in one *string* rather than as an element of a list, which is
// the reading that has no unset answer: a position past the end of a string is
// empty, where an element that is not there is missing.
//
// The name's own reading rather than the subscript's, because that is what the
// axis is about — `${v[5]}` on `v=x` is empty at 0 in the column that reads a
// scalar this way and a refusal in the two that do not. An association is
// asked first because a declared one is answered on an earlier branch of
// arraySubscript and would look like a scalar here.
func (r *Runner) subscriptReadsCharacters(e *syntax.ParamExpr) bool {
	if r.sem().ScalarSubscriptIsACharacter != Yes || e.IndexFlags != nil {
		return false
	}
	if isAssoc := r.assocDeclared(e.Name); isAssoc {
		return false
	}
	_, scalar, ok := r.subscriptTarget(e)
	return ok && scalar
}

// unboundSigilWording is the `set -u` refusal for a parameter whose name is
// not a variable name — a positional, and `$!`.
//
// One wording for both because it is one measurement: bash writes the `$` back
// for each of them and says `unbound variable`, and the other three write the
// name alone and say `parameter not set`, which is what UnboundVariable
// already holds. Empty means the two are the same line.
//
// The sigil follows the **spelling** and not the parameter. Measured
// 2026-09-18 from a two-line script file, `set -u` and then the expansion:
//
//	$7     $7: unbound variable       ${7}     7: unbound variable
//	$!     $!: unbound variable       ${!}     !: unbound variable
//	$x     x: unbound variable        ${x}     x: unbound variable
//
// so bash writes back what was typed in front of the name, and a name gets
// nothing either way. This is not an axis: bash is the only column with a
// sigil at all — zsh, ksh93 and dash say `parameter not set` for every one of
// the six — so the braced half is that one wording's rule rather than a place
// the panel divides. The wording is still the dialect's, which is why the
// spelling decides between the two fields rather than editing either (#3466).
func (r *Runner) unboundSigilWording(e *syntax.ParamExpr, name string) string {
	format := r.diag().UnboundPositional
	if format == "" || !e.Bare {
		format = r.diag().UnboundVariable
	}
	return Wording(format, "%s: parameter not set", name)
}

// isPositional reports whether a parameter name is a positional one.
func isPositional(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// expandDollarSingle decodes the escapes `$'…'` gives meaning to.
//
// Most of the table is unanimous across every shell that has the form at all,
// and docs/spec/grammar/tokenization.md records it escape by escape. Three
// places are not, and each is an axis rather than a choice made here: what
// `\c` means, what a backslash before an unclaimed character does, and
// whether a decoded NUL ends the text. All three are asked only where the
// input reaches them.
func (r *Runner) expandDollarSingle(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			i++
			continue
		}
		goesOn := true
		switch c := s[i+1]; {
		case c == 'x':
			i, goesOn = r.dollarSingleHexEscape(&b, s, i)
		case c == 'u' || c == 'U':
			i, goesOn = r.dollarSingleCodePointEscape(&b, s, i, c)
		case c >= '0' && c <= '7':
			n, used := scanBase(s[i+1:], 8, 3)
			goesOn = r.writeDecodedByte(&b, r.octalEscapeByte(n))
			i += 1 + used
		case c == 'C' || c == 'M':
			i, goesOn = r.dollarSingleCaretMetaEscape(&b, s, i, c)
		case c == 'c':
			i, goesOn = r.dollarSingleControlEscape(&b, s, i, c)
		default:
			if v, ok := r.dollarSingleEscape(c); ok {
				b.WriteByte(v)
				i += 2
				continue
			}
			r.writeUnknownEscape(&b, c)
			i += 2
		}
		if !goesOn {
			// A decoded NUL that ends the text, or a refusal: what was
			// decoded before it is the whole of the value.
			return b.String()
		}
	}
	return b.String()
}

// dollarSingleHexEscape decodes a `\x` escape at i for expandDollarSingle. It
// returns where the text goes on, and false where the escape ended it.
func (r *Runner) dollarSingleHexEscape(b *strings.Builder, s string, i int) (int, bool) {
	if i+2 < len(s) && s[i+2] == '{' {
		if p := r.dollarSingleBracedHex(); bracedHexIsAnEscape(p) {
			n, used, next := bracedHexRun(s, i+2)
			if used > 2 && p == DollarSingleBracedHexIsACodePoint {
				// A run past two digits is a code point in the
				// reading that takes one, written by the shell's
				// own encoder — the same road the undelimited
				// escape takes there, since the braces changed
				// where the digits end and not what they mean.
				b.WriteString(EncodeCodePoint(n))
				return next, true
			}
			// Otherwise a byte: the low eight bits of whatever the
			// digits came to, however many there were, and a zero
			// for no digits at all — `$'\x{}'` and `$'\x{'` are the
			// NUL that DollarSingleNul then answers for. The brace
			// form has that rule of its own, which is why an empty
			// run here does not ask
			// DollarSingleDigitlessEscapeIsAZeroByte: bash answers
			// that No and still reads this as a zero.
			return next, r.writeDecodedByte(b, byte(n))
		}
		// Not this dialect's escape, so the `\x` has no digit after
		// it and the braces are ordinary text. Falling through
		// rather than deciding here keeps the two readings of a
		// digitless escape in one place.
	}
	n, used := hexEscapeRun(s[i+2:], r.dollarSingleHexEveryDigit(s[i+2:]))
	if used == 0 {
		return i + 2, r.digitlessEscape(b, `\x`)
	}
	if used <= 2 {
		// One or two digits are a byte in every reading, which is
		// the road to a NUL that DollarSingleNul answers.
		return i + 2 + used, r.writeDecodedByte(b, byte(n))
	}
	// A longer run is a code point, in the one reading that takes
	// one. The encoder is the shell's own — a value past the last
	// code point is written in the extended form UTF-8 has room
	// for rather than refused, which is measured.
	b.WriteString(EncodeCodePoint(n))
	return i + 2 + used, true
}

// dollarSingleCodePointEscape decodes a `\u` or `\U` escape at i for
// expandDollarSingle, as dollarSingleHexEscape does a `\x`.
func (r *Runner) dollarSingleCodePointEscape(b *strings.Builder, s string, i int, c byte) (int, bool) {
	if !r.ask(r.sem().DollarSingleUnicodeEscapes, `$'\u': a code point escape`) {
		// A shell whose `$'…'` has no Unicode escape at all, so
		// the backslash is before a character nothing here claims
		// and the unknown rule decides it — the digits after it
		// are ordinary characters of the text. bash 3.2 and
		// BusyBox ash (#3270).
		r.writeUnknownEscape(b, c)
		return i + 2, true
	}
	width := 4
	if c == 'U' {
		width = 8
	}
	n, used := scanBase(s[i+2:], 16, width)
	if used == 0 {
		return i + 2, r.digitlessEscape(b, `\`+string(c))
	}
	if n == 0 {
		if !r.writeDecodedByte(b, 0) {
			return i, false
		}
	} else {
		// The same reader every other site that has this escape
		// uses, locale and all: the character, the escape written
		// back, or a refusal — see Runner.CodePointEscapeText. It
		// is also the core's one encoder, which WriteRune was not:
		// a surrogate and a value past the last code point are the
		// encoding itself in every shell that has the escape, and
		// a rune conversion makes both a replacement character.
		//
		// This is the one site of the five in the **core**, and it
		// is where the axis's third answer comes from: a shell with
		// `$'…'` and no `\u` anywhere else writes the character
		// whatever the locale says (#2021).
		text, refused := r.CodePointEscapeText(n)
		if refused {
			// A word that was never finished, so the command it
			// belonged to never runs. Measured 2026-09-11 under
			// `LC_ALL=C`: `x=$'a\u00e9Z'; echo AFTER` writes the
			// complaint, nothing else, and leaves status 1 — where
			// the same refusal inside a builtin leaves 0.
			r.RefuseCodePointExpanding()
			return i, false
		}
		b.WriteString(text)
	}
	return i + 2 + used, true
}

// dollarSingleCaretMetaEscape decodes a `\C` or `\M` escape at i for
// expandDollarSingle, as dollarSingleHexEscape does a `\x`.
func (r *Runner) dollarSingleCaretMetaEscape(b *strings.Builder, s string, i int, c byte) (int, bool) {
	p := r.dollarSingleCaretMeta()
	if !caretMetaIsAnEscape(p) || !caretMetaWritten(p, s, i) {
		// A shell without them, or one whose vocabulary this
		// spelling is not in — ksh93's `\M` is only an escape when
		// a `-` follows it. Either way the backslash is before a
		// character nothing here claims, and the unknown rule
		// decides it.
		r.writeUnknownEscape(b, c)
		return i + 2, true
	}
	v, next, ok := r.caretMetaEscape(p, s, i)
	if !ok {
		// Nothing left to make a byte out of: measured, `$'x\C'`
		// and `$'x\M-'` are both `x` in the shell that has them,
		// the escape producing nothing rather than the characters
		// it was written with.
		return next, true
	}
	return next, r.writeDecodedByte(b, v)
}

// dollarSingleControlEscape decodes a `\c` escape at i for expandDollarSingle,
// as dollarSingleHexEscape does a `\x`.
func (r *Runner) dollarSingleControlEscape(b *strings.Builder, s string, i int, c byte) (int, bool) {
	p := r.dollarSingleControl()
	if p == DollarSingleControlAbsent {
		// The shell has no `\c` escape, so the backslash is before a
		// character nothing claims and the unknown rule decides it.
		r.writeUnknownEscape(b, c)
		return i + 2, true
	}
	x, next, ok := r.controlArgument(p, s, i+2)
	if !ok {
		// Nothing left to make a control character out of. ksh93
		// drops the escape and produces nothing; bash keeps the two
		// characters, the way it keeps any escape it cannot read.
		if p != DollarSingleControlToggled {
			r.writeUnknownEscape(b, c)
		}
		return i + 2, true
	}
	return next, r.writeDecodedByte(b, controlByte(p, x))
}

// simpleEscape is the byte a one-character escape stands for, and whether the
// character names one at all.
//
// Every entry here is unanimous across **all six** columns that have the form
// — bash 5.3, that binary as `sh`, bash 3.2, ksh93, zsh and BusyBox ash; dash
// has no `$'…'` to disagree with — so nothing left in this table is an axis.
//
// The comment this replaces said the same thing of a longer table and named
// three shells to prove it, which was a panel written before ash had a column
// (#3270). `\e`, `\E` and `\?` were in it and BusyBox has none of the
// three, so they left for DollarSingleEscEscape and DollarSingleQuestionEscape
// and Runner.dollarSingleEscape is what reads the whole set now. A table
// declared unanimous over the columns that happened to be in the room is the
// shape of #3226 and #3248 as well.
//
// It is a function rather than part of the loop because `\c` has to read the
// same table: ksh93 controls the character an escape *produced*, so
// `$'\c\t'` is control-tab there.
func simpleEscape(c byte) (byte, bool) {
	switch c {
	case 'n':
		return '\n', true
	case 't':
		return '\t', true
	case 'r':
		return '\r', true
	case 'a':
		return '\a', true
	case 'b':
		return '\b', true
	case 'f':
		return '\f', true
	case 'v':
		return '\v', true
	case '\\', '\'', '"':
		return c, true
	}
	return 0, false
}

// dollarSingleEscape is the whole one-character escape set: simpleEscape's
// unanimous entries, and the two a dialect answers for itself.
//
// Both answers are asked here rather than at the loop because `\c` and `\C-`
// read the same set — the argument of a control escape may be written as an
// escape, and the shell that decodes before controlling decodes with this
// table. Only ksh93 and zsh reach those readers — the other two dialects
// answer Absent at both `\c` and `\C` — and both answer Yes to both axes, so
// threading the answers through changes nothing there while keeping the two
// ends of one table from drifting apart, which is what #556 was.
func (r *Runner) dollarSingleEscape(c byte) (byte, bool) {
	switch c {
	case 'e', 'E':
		return 0x1b, r.ask(r.sem().DollarSingleEscEscape, `$'\e': the escape character`)
	case '?':
		return '?', r.ask(r.sem().DollarSingleQuestionEscape, `$'\?'`)
	}
	return simpleEscape(c)
}

// controlArgument is the character `\c` applies to, where the escape ends, and
// whether there was anything there at all.
//
// The two decoding policies read the argument differently, and it shows only
// where the argument is itself written as an escape. bash takes the raw byte,
// so `$'\c\t'` is control-backslash followed by a `t` — with the one
// exception that a doubled backslash is read as the single character it
// stands for. ksh93 decodes first, so the same text is control-tab.
func (r *Runner) controlArgument(p DollarSingleControlPolicy, s string, i int) (byte, int, bool) {
	switch {
	case i >= len(s):
		return 0, i, false
	case s[i] != '\\':
		return s[i], i + 1, true
	case i+1 >= len(s):
		// A backslash with nothing after it escapes the end of the text, so
		// what `\c` controls is that nothing: `\c\` at the end of a printf
		// format is control-NUL and not control-backslash. Only a format
		// reaches this — a `$'…'` cannot end in a lone backslash, because
		// the one before the closing quote escapes it.
		return 0, i + 1, true
	case p == DollarSingleControlMasked:
		if s[i+1] == '\\' {
			return '\\', i + 2, true
		}
		return '\\', i + 1, true
	}
	switch c := s[i+1]; {
	case c == 'x':
		if n, used := scanBase(s[i+2:], 16, 2); used > 0 {
			return byte(n), i + 2 + used, true
		}
	case c >= '0' && c <= '7':
		n, used := scanBase(s[i+1:], 8, 3)
		return byte(n), i + 1 + used, true
	default:
		if v, ok := r.dollarSingleEscape(c); ok {
			return v, i + 2, true
		}
	}
	// An escape ksh93 does not know loses its backslash, and what `\c`
	// controls is the character that survives.
	return s[i+1], i + 2, true
}

// caretMetaEscape reads the `\C-…` or `\M-…` starting at i, where s[i] is
// the backslash, and returns the byte it comes to and the offset past it. ok
// is false when the escape has no argument at all, which produces nothing.
//
// The separating `-` is optional and the argument may be a further escape,
// this one included. Measured on zsh 5.9.2, 2026-09-08, by `od`:
//
//	$'\C-A'  01   $'\CA'      01   the dash is optional
//	$'\C-a'  01   $'\C-1'     11   the argument is masked, not uppercased
//	$'\C-?'  7f   $'\C-\x7f'  1f   and `?` alone is the delete byte
//	$'\C-\M-?' 9f              which a meta bit takes it out of
//	$'\C--'  0d   $'\C- '     00   every other character is masked plainly
//	$'\M-x'  f8   $'\Mx'      f8   meta sets the high bit
//	$'\M-\t' 89   $'\M-\C-?'  ff   over whatever the argument came to
//	$'\C-\M-x' 98              and the mask keeps the high bit it finds
//	$'x\C'   78   $'x\M-'     78   an escape with no argument is nothing
//
// One measured spelling is not reproduced: `$'\C-\C-?'` is 7f on that shell
// where masking twice gives 1f, so its `?` rule survives a control it has
// already applied. A doubled control is written nowhere — the flag that
// writes these never nests one — and reproducing it would mean carrying the
// argument's *spelling* past the point it became a byte.
func (r *Runner) caretMetaEscape(p DollarSingleCaretMetaPolicy, s string, i int) (byte, int, bool) {
	meta := s[i+1] == 'M'
	if p == DollarSingleCaretMetaFoldedWithNoDash {
		if meta {
			// `\M-` is the escape byte itself and takes no argument at all:
			// measured, `$'\M-x'` is 1b then a literal `x`, and `$'\M-'`
			// alone is 1b. caretMetaWritten has already refused a `\M` with
			// no dash behind it.
			return 0x1b, i + 3, true
		}
		// No dash in the spelling, so the character after `\C` *is* the
		// argument — `$'\C-A'` is this escape applied to `-`.
		x, next, ok := r.caretMetaArgument(p, s, i+2)
		if !ok {
			return 0, next, false
		}
		// Folded up and then exclusive-ored, which is one rule rather than a
		// mask with exceptions: `a` and `A` both come to 01, `?` to 7f and
		// `1` to `q`, with no character outside it.
		if x >= 'a' && x <= 'z' {
			x -= 'a' - 'A'
		}
		return x ^ 0x40, next, true
	}
	j := i + 2
	if j < len(s) && s[j] == '-' {
		j++
	}
	x, next, ok := r.caretMetaArgument(p, s, j)
	if !ok {
		return 0, j, false
	}
	if meta {
		return x | 0x80, next, true
	}
	if x == '?' {
		// The one character the mask is not applied to, and it is the byte
		// exactly rather than its low seven bits: measured, `$'\C-\x3f'` is
		// 7f like `$'\C-?'`, where `$'\C-\M-?'` is 9f and not ff — the meta
		// bit takes the argument out of the rule rather than riding through
		// it.
		return 0x7f, next, true
	}
	// 0x9f and not 0x1f: the high bit is kept, so a meta byte stays one.
	return x & 0x9f, next, true
}

// caretMetaIsAnEscape reports whether the policy has these escapes at all.
// A shell without them and one that has not said reach the same place here —
// the unknown-escape rule — and they are told apart by the report
// dollarSingleCaretMeta has already made.
func caretMetaIsAnEscape(p DollarSingleCaretMetaPolicy) bool {
	return p == DollarSingleCaretMetaMaskedWithAnOptionalDash ||
		p == DollarSingleCaretMetaFoldedWithNoDash
}

// caretMetaWritten reports whether the two characters at i are this dialect's
// escape at all, which only one of the two readings ever answers no to.
//
// ksh93's `\M` is an escape only with a `-` behind it: `$'\Mx'` is `Mx`
// there and `$'\M'` is `M`, so the spelling falls to the unknown-escape rule
// rather than to this reader. zsh's takes the dash or leaves it, so every
// `\C` and `\M` in a `$'…'` is its escape.
func caretMetaWritten(p DollarSingleCaretMetaPolicy, s string, i int) bool {
	if p != DollarSingleCaretMetaFoldedWithNoDash || s[i+1] != 'M' {
		return true
	}
	return i+2 < len(s) && s[i+2] == '-'
}

// caretMetaArgument reads the one character, or escape, that a `\C-` or
// `\M-` controls.
//
// It is this file's own reading rather than controlArgument's, because that
// one answers for `\c` and carries three shells' policies for it; the two
// agree on the ordinary escapes and only this one takes a nested `\C-`.
func (r *Runner) caretMetaArgument(p DollarSingleCaretMetaPolicy, s string, i int) (byte, int, bool) {
	switch {
	case i >= len(s):
		return 0, i, false
	case s[i] != '\\' || i+1 >= len(s):
		return s[i], i + 1, true
	}
	switch c := s[i+1]; {
	case (c == 'C' || c == 'M') && caretMetaWritten(p, s, i):
		return r.caretMetaEscape(p, s, i)
	case c == 'x':
		if n, used := scanBase(s[i+2:], 16, 2); used > 0 {
			return byte(n), i + 2 + used, true
		}
	case c >= '0' && c <= '7':
		n, used := scanBase(s[i+1:], 8, 3)
		return byte(n), i + 1 + used, true
	default:
		if v, ok := r.dollarSingleEscape(c); ok {
			return v, i + 2, true
		}
	}
	// An escape nothing claims loses its backslash, and what is controlled
	// is the character that survives.
	return s[i+1], i + 2, true
}

// writeDecodedByte writes one byte an escape decoded to, reporting whether
// decoding carries on.
//
// A zero byte is the interesting one, and it splits the panel three ways
// rather than two — see Semantics.DollarSingleNul. Where a shell holds a word
// as a C string there is nothing after it to hold, so `$'a\0b'` is `a` and
// only the *span* ends: `$'a\0b'ccc` is `accc`, because the rest of the word
// was never inside the quotes. zsh counts its strings and keeps all three
// bytes. BusyBox ash does neither and simply drops it, which is `ab` at
// length 2 with the rest of the span still following.
func (r *Runner) writeDecodedByte(b *strings.Builder, c byte) bool {
	if c == 0 {
		switch r.dollarSingleNul() {
		case DollarSingleNulEndsTheSpan:
			return false
		case DollarSingleNulIsDropped:
			// Neither written nor an end: decoding carries on with the byte
			// left out.
			return true
		case DollarSingleNulUnspecified:
			// Refused, and dollarSingleNul has already said so. Stopping
			// here rather than writing the byte keeps a refused axis from
			// also producing a value.
			return false
		}
	}
	b.WriteByte(c)
	return true
}

// octalEscapeByte is the byte a `$'\NNN'` comes to, where the two readings
// of an escape whose value is past 255 part — see
// Semantics.DollarSingleOctalPastAByteDropsTheLastDigit.
//
// The digits are already scanned when this is reached, so nothing here moves
// where the escape ends: the question is only which byte the value it read
// stands for. Dividing by eight is the first two digits' value, since the
// third contributed the low three bits and nothing else.
func (r *Runner) octalEscapeByte(n int) byte {
	if n <= 0xff {
		// Every column agrees on a value that fits, so a `$'\101'` puts no
		// question to the dialect and an unanswered one is never refused
		// for an escape that could not have split the panel.
		return byte(n)
	}
	if r.ask(r.sem().DollarSingleOctalPastAByteDropsTheLastDigit,
		`$'\NNN': an octal escape whose value is past a byte`) {
		return byte(n / 8)
	}
	return byte(n)
}

// dollarSingleHexEveryDigit is whether a `\x` inside `$'…'` takes every
// hexadecimal digit that follows rather than stopping at two — see
// Semantics.DollarSingleHexReadsEveryDigit.
//
// Asked only where the two readings can differ, which is a run of three
// digits or more: `$'\x41'` and `$'\x4z'` are the same byte either way, and
// a `$'…'` with no long run in it puts no question to the dialect.
func (r *Runner) dollarSingleHexEveryDigit(digits string) bool {
	if len(digits) < 3 {
		return false
	}
	for i := range 3 {
		if digitValue(digits[i]) < 0 {
			return false
		}
	}
	return r.ask(r.sem().DollarSingleHexReadsEveryDigit,
		"a `\\x` escape reading past two hexadecimal digits")
}

// digitlessEscape writes what `\x`, `\u` or `\U` with no digit after it
// comes to, reporting whether decoding carries on.
//
// Two answers and they are a conflict: one keeps the two characters as they
// were written and the other reads a zero byte and goes on with the text —
// see Semantics.DollarSingleDigitlessEscapeIsAZeroByte. The zero goes through
// writeDecodedByte, so the shell that ends a span at a NUL ends it here too.
func (r *Runner) digitlessEscape(b *strings.Builder, written string) bool {
	if r.ask(r.sem().DollarSingleDigitlessEscapeIsAZeroByte,
		"a `\\x` escape with no hexadecimal digit after it") {
		return r.writeDecodedByte(b, 0)
	}
	b.WriteString(written)
	return true
}

// writeUnknownEscape writes a backslash before a character no escape claims.
func (r *Runner) writeUnknownEscape(b *strings.Builder, c byte) {
	if r.dollarSingleUnknown() == DollarSingleUnknownKeepsBackslash {
		b.WriteByte('\\')
	}
	b.WriteByte(c)
}

// controlByte is what `\cX` decodes to, which is two different arithmetics.
//
// Both uppercase a letter first — `$'\ca'` is 0x01 and not 0x21 anywhere that
// decodes it at all — and then either keep the low five bits or toggle bit 6.
// Those agree over `@` through `_`, which is every letter and six symbols,
// and disagree over everything else: `$'\c1'` is 0x11 one way and `q` the
// other.
func controlByte(p DollarSingleControlPolicy, x byte) byte {
	if x >= 'a' && x <= 'z' {
		x -= 'a' - 'A'
	}
	switch p {
	case DollarSingleControlMasked:
		if x == '?' {
			return 0x7f
		}
		return x & 0x1f
	case DollarSingleControlToggled:
		return x ^ 0x40
	}
	return 0
}

// scanBase reads up to max digits in the given base, reporting how many it
// used so the caller can tell "no digits at all" from a zero.
// hexEscapeRun reads the digit run of a `\x`, under the two readings the
// panel has: two digits at most, or every digit that follows.
//
// One reader for the two sites that have the escape — a `printf` format and
// `$'…'` — because there is one hexadecimal escape and not two, which is the
// lesson #556 left. A run longer than two is a code point and the value is
// allowed to overflow: ksh93 keeps the low bits of a run past what an integer
// holds, so `$'\x41414141414141414141'` and `$'\x41414141'` are the same six
// bytes there.
// bracedHexIsAnEscape reports whether the policy has the `\x{…}` form at all.
// A dialect without it and one that has not said reach the same place — the
// undelimited escape, with no digit after it — and they are told apart by the
// report dollarSingleBracedHex has already made.
func bracedHexIsAnEscape(p DollarSingleBracedHexPolicy) bool {
	return p == DollarSingleBracedHexIsAByte || p == DollarSingleBracedHexIsACodePoint
}

// bracedHexRun reads the `\x{…}` whose brace is at i, and returns the value of
// the digits, how many there were, and the offset past the escape.
//
// The brace is what ends the run, so every digit is taken however many there
// are: it is the one hexadecimal escape whose length no axis bounds. A run
// that meets something else stops there and leaves it — `$'\x{4z'` is 04 and
// then a `z` in both columns that have the form — and the closing brace is
// consumed when it is the thing that stopped it, so `$'\x{41}b'` is `Ab` and
// `$'\x{41'` at the end of the text is `A`.
func bracedHexRun(s string, i int) (n, used, next int) {
	n, used = scanBase(s[i+1:], 16, len(s)-(i+1))
	next = i + 1 + used
	if next < len(s) && s[next] == '}' {
		next++
	}
	return n, used, next
}

func hexEscapeRun(digits string, everyDigit bool) (int, int) {
	if !everyDigit {
		return scanBase(digits, 16, 2)
	}
	return scanBase(digits, 16, len(digits))
}

func scanBase(s string, base, maxDigits int) (int, int) {
	n, used := 0, 0
	for used < maxDigits && used < len(s) {
		d := digitValue(s[used])
		if d < 0 || d >= base {
			break
		}
		n = n*base + d
		used++
	}
	return n, used
}

func digitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// ifsFirst is the separator `*` joins with: the first character of IFS, a
// space when IFS is unset, and nothing at all when IFS is set but empty.
//
// A **character** and not a byte, which is Semantics.JoinTakesTheFirstCharacterOfIFS
// — a separator taken by the byte writes half a character between every pair
// of words, and the joined value then holds a sequence the encoding refuses.
//
// The question is put only where it can matter: an `IFS` whose first byte is
// ASCII is the same separator under either reading, so the space, the tab,
// the newline and the colon a script actually sets never reach an axis, and
// neither does anything under the corpus harness's `LC_ALL=C`.
func (r *Runner) ifsFirst(ifs string, set bool) string {
	if !set {
		return " "
	}
	if ifs == "" {
		return ""
	}
	if isASCII(ifs[:1]) {
		return ifs[:1]
	}
	codeset, wide := r.countsTheLocalesWideUnits()
	if !wide ||
		!r.ask(r.sem().JoinTakesTheFirstCharacterOfIFS, "a list joining on a whole character of `IFS`") {
		return ifs[:1]
	}
	return ifs[:characterWidth(ifs, codeset)]
}

// namesWithPrefix is every variable name beginning with prefix, sorted.
//
// Sorted because the shells that have this return them so, and because a map
// has no order to inherit: without it the same script would print its names
// differently on different runs.
//
// It reads the same places a lookup does — what the shell has set, and what
// it inherited — and skips what `unset` took away, so a name that cannot be
// read is not listed either.
//
// A compound variable's own name is among those places, and it has to be:
// ksh93's `c=(a=1 b=(y=2)); ${!c.@}` answers `c.a c.b c.b.y`, so the *branch*
// `c.b` is listed beside the leaf under it. A branch holds no value of its own
// and so is in none of the value tables — see interp/compoundvariable.go,
// where the mark is the only record that the name exists — and without this
// the enumeration skipped every interior node and answered `c.a c.b.y`.
// Nothing outside ksh ever puts a name in that table, so no other dialect's
// listing moves.
func (r *Runner) namesWithPrefix(prefix string) []string {
	seen := map[string]bool{}
	var out []string
	// listed is add without the removal skip: a name the shell knows even
	// though nothing is stored under it. Split out rather than repeated so
	// the prefix test and the de-duplication stay in one place.
	listed := func(name string) {
		if seen[name] || !strings.HasPrefix(name, prefix) {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	add := func(name string) {
		if r.attrHas(name, attrRemoved) {
			return
		}
		listed(name)
	}
	for name := range r.varsRange() {
		add(name)
	}
	// The compound tables, which are not a second view of Vars: an array has
	// a scalar cell beside it and a keyed table has none at all — see
	// exportedTables, whose whole reason for existing is that the walk over
	// Vars cannot see one. So a shell holding `declare -A m=([k]=v)` and
	// nothing else knew the name everywhere a lookup, a listing or an export
	// asks and did not know it here, and `${!m@}` came to nothing. What a
	// caller then does with nothing is the damage: `declare -p ${!m@}` is
	// `declare -p` with no operands, which prints the whole shell.
	//
	// Both tables and not only the keyed one, because a name is meant to be
	// listed for being a name rather than for which table happens to hold
	// it, and a route that stores an array without a scalar cell would
	// otherwise reopen this exactly as quietly.
	//
	// compound is add with the declared-only question in front of it: a
	// table a declaration brought into being and nothing has written to is
	// a name one column lists and another does not. The question is put
	// only where such a name is actually a candidate — it carries the
	// prefix, no other table has already offered it, and the record says
	// declared-only — so a shell that has written to what it declared never
	// reaches the axis at all.
	compound := func(name string) {
		if r.attrHas(name, attrDeclaredOnlyCompound) && !seen[name] && !r.attrHas(name, attrRemoved) &&
			strings.HasPrefix(name, prefix) &&
			!r.ask(r.sem().PrefixListingNamesADeclaredOnlyCompound,
				"a prefix listing naming a compound a declaration brought into being and nothing has written to") {
			return
		}
		add(name)
	}
	for name := range r.arraysRange() {
		compound(name)
	}
	for name := range r.assocsRange() {
		compound(name)
	}
	for name := range r.producersRange() {
		add(name)
	}
	// And the produced compounds, for the reason r.Dynamic is here: a name
	// whose value is made up on each read is still a name this shell answers
	// for, so a listing that skipped it would disagree with the lookup
	// standing next to it.
	for name := range r.arrayProducersRange() {
		add(name)
	}
	for name := range r.assocProducersRange() {
		add(name)
	}
	for k := range r.inheritedEnv {
		add(k)
	}
	for name := range r.compoundVariable {
		add(name)
	}
	// And the name references, which are in none of the tables above: a
	// reference is a name the shell has and not a value it stored. Measured
	// 2026-09-15 on bash 5.3.15, `v=1; declare -n r=v; echo "${!r@}"` writes
	// `r` — the reference's own name and not the target's — so the listing
	// is over the names this shell knows rather than over what they reach.
	//
	// listed rather than add, so the reference survives the removal its own
	// declaration records: a `-n` over a name that held a value empties the
	// cell under it (#3084), and a skip on that record took the reference's
	// name out of the listing with the value. Measured on bash 5.3.20 —
	// `r=OUTER; declare -n r=v; ${!r@}` answers `r`, and the same listing
	// behind an `unset -n r` answers nothing, which is this loop no longer
	// having the name to offer.
	for name := range r.nameref {
		listed(name)
	}
	// And a namespace's keys, which are the names it reads through to as
	// well as the members it holds. Measured: `gv=GLOBAL; namespace ns {
	// x=1; }` then `${!.ns.@}` answers the shell's ordinary parameters and
	// `gv` and `x`, all spelled `.ns.…`. That is the listing half of the
	// fall-through the reads already make — see interp/namespace.go — and it
	// is the one place a namespace is more than the members under it.
	for _, name := range r.namespaceKeys(prefix) {
		listed(name)
	}
	sort.Strings(out)
	return out
}

// withoutTheExactName drops the name that *is* the prefix, leaving the names
// that extend it.
//
// A filter over the finished list rather than a condition inside
// namesWithPrefix, because the two readings differ only in this one name and
// the sources, the skips and the ordering are the same question under both.
//
// # A member path keeps its own name
//
// The axis was measured over plain names, and the exclusion is a rule about
// plain names: a prefix with a **dot** in it lists the name it spells.
// Measured 2026-09-20 against AT&T ksh93u+ 2012-08-01 (`/bin/ksh`), script
// files under `env -i PATH=/usr/bin:/bin LC_ALL=C` with standard input on the
// null device, over `typeset zz=(a=1 ab=2 n=(y=7))`:
//
//	written        ksh93u+                 here, before
//	${!zz.a@}      zz.a zz.ab              zz.ab
//	${!zz.n@}      zz.n zz.n.y             zz.n.y
//	${!zz.n.y@}    zz.n.y                  (nothing)
//	${!zz@}        zz.a zz.ab zz.n zz.n.y  the same — `zz` itself is dropped
//	${!zz.@}       the same four           the same four
//
// So it is not "a compound is listed": the compound `zz` is left out of the
// fourth row exactly as a scalar is, and the member `zz.a` is listed in the
// first exactly as the nested compound `zz.n` is in the second. The dot is
// the whole of the split, and the last two rows are the controls that say the
// listing itself was never the wrong half.
//
// Not an axis, for the reason a compound variable is not one: a name with a
// dot in it is one column's construct, so the other columns cannot answer
// this and a flip could not move them. The plain-name reading they *do* split
// on is untouched — `foo=1; foobar=2; ${!foo@}` is `foobar` here and `foo
// foobar` in bash, which is Semantics.NamePrefixListingExcludesTheExactName
// and stays there.
//
// A namespace is spelled with a dot too and lands on the same side of it:
// `namespace ns { x=1; }` then `${!.ns.x@}` answers `.ns.x` there, where the
// exclusion would have answered nothing.
func withoutTheExactName(names []string, prefix string) []string {
	if strings.Contains(prefix, memberSep) {
		return names
	}
	out := names[:0:0]
	for _, name := range names {
		if name == prefix {
			continue
		}
		out = append(out, name)
	}
	return out
}

// nestedWords expands the expansion standing where a parameter name would —
// the `${v}` of `${${v}#a}` — and reports whether it came to anything.
//
// It is an ordinary word expansion, deliberately: the inner expansion may be
// a parameter, a command substitution or an arithmetic one, may carry its own
// flags, and may itself be nested, and every one of those is already answered
// by the word pipeline. Reaching for the parameter machinery directly would
// have re-answered a subset of it.
//
// "Set" is whether the inner produced a field at all, which is what the outer
// `:-` and its family test. An inner naming nothing produces none, so
// `${${u}:-d}` substitutes and `${${v}:-d}` on an empty value does too — the
// colon's own rule, unchanged.
func (r *Runner) nestedWords(e *syntax.ParamExpr) (words []string, set, isList bool) {
	// Whatever this call comes to is held for the next reader of the same
	// node in the same span, whether it was expanded here or taken from the
	// hold. There is more than one reader — a conditional asks `testFires`
	// whether its test fires, the list path asks `listBase` whether the
	// inner is a list, and the scalar path asks for the value behind both —
	// and each of them wants what the inner came to rather than a fresh run
	// of it.
	//
	// **Putting it back is the half #1404 was missing**, and it is why this
	// is registered ahead of the read rather than behind it: the hold was
	// filled by the list path alone and emptied by whoever read it first, so
	// the *third* reader found nothing and expanded the inner again.
	// `${${$(cmd):-d}}` ran its command twice for that reason, and a run is
	// not recoverable from the value.
	defer func() {
		r.holdNested(e, words, set, isList)
		r.nestedShape = nestedShapeMemo{
			node: e, isList: isList, known: true,
			set: set, empty: strings.Join(words, "") == "",
		}
	}()
	if nestedWords, nestedSet, nestedIsList, ok := r.takeNested(e); ok {
		// Already expanded for this span. Every answer is handed over,
		// list-ness included: the question is about the inner's shape, and
		// asking it again would mean expanding the inner again.
		return nestedWords, nestedSet, nestedIsList
	}
	if e.Inner == nil || len(e.Inner.Spans) == 0 {
		return []string{""}, false, false
	}
	// The inner's subscript is read by both of the questions below — what the
	// inner came to, and whether its shape keeps its fields — and they are
	// two readers of one expansion. Held here, where both are inside, rather
	// than around either: `${${a[$(f)]}}` ran `f` four times where zsh 5.9.2,
	// the one grammar with the construct, runs it once. See
	// subscriptSubstHold (#3240).
	defer r.armSubscriptSubsts(e.Inner.Spans[0]).undo()
	if e.Index != nil {
		// `${${v}[2]}` subscripts what the inner came to, which is a second
		// question on top of this one and is answered in interp/nestedsub.go
		// — including which of the inner's shapes a subscript may follow at
		// all. The fields below are the whole of what it reads.
		return r.nestedSubscript(e)
	}
	if span := e.Inner.Spans[0]; span.Kind == syntax.ParamExp && span.Param != nil {
		if refused, empty := r.undeclaredIndirection(span.Param); refused {
			// `${(P)nope-x}` on a name nothing declared is a bad
			// substitution nested as well as not, and refused before its
			// word runs: measured on zsh 5.9.2, `"${${(P)nope-$(echo RAN
			// >&2)}}"` says `bad substitution` and nothing else, where
			// `"${${(P)nope:-dflt}}"` is empty.
			return []string{""}, false, false
		} else if empty {
			// And `${(P)nope?}` with no word comes to nothing, without a
			// word about it, as it does not nested.
			return []string{""}, true, false
		}
	}
	if name, isRef := r.nestedParamReference(e.Inner.Spans[0]); isRef {
		// A `(P)` inner is a *reference* here, as it is to a subscript on
		// it: the rest of its group runs on the name, and what the nesting
		// reads is the parameter that name refers to, elements and all.
		// Measured on zsh 5.9.2 with `b=(yy x)`, `B=(Q R)` and `n=b`
		// (#6191):
		//
		//	"${(j:|:)${(P)n}}"        yy|x   the elements reach the join,
		//	"${(j:|:)"${(P)n}"}"      yy|x   quoted inner or not
		//	"${(j:|:)${(PU)n}}"       Q|R    `U` ran on the name, `b` to `B`
		//	"${(j:|:)${(P)n/b/B}}"    Q|R    and so does the operator
		//	"${(j:|:)${(P)u:-n}}"     b      `${n}`, with `u` unset
		//	"${(j:|:)${(P)n:#b}}"     ``     the name filtered away
		//	b=(x '' y); ${(j:|:)${(P)n}}  x||y   an empty element is a value
		//
		// where the same `(P)` not nested runs its operator on the value:
		// `${(P)n/y/z}` is `zy x`. The reading a level up is the ordinary
		// one, so `"${(j:|:)${${(P)n}}}"` is `yy x` — the middle level
		// joined what it was handed, as quotes join a list.
		ref := r.referenceNode(name, nil, e.Src)
		words, set, isList = r.flagBase(ref)
		if len(words) == 0 {
			return []string{""}, set, isList
		}
		return words, set, isList || len(words) > 1
	}
	words = r.nestedInnerFields(e)
	if len(words) == 0 {
		// No field is still a *value*: the empty string, and set. Measured —
		// `a=(); ${${a[@]}-d}` is empty in the shell with the grammar, where
		// `${nosuch-d}` is `d`, so the colon-less test finds something here
		// however little the inner came to.
		//
		// Here rather than in nestedInnerFields, because a subscript counts
		// what the inner came to and an empty list has no element to count:
		// `a=(); ${${a[@]}[(i)x]}` is 1, the position an append would take,
		// where a list holding one empty field would answer 2.
		//
		// Not a list: an empty inner leaves the outer `:-` to fire on the
		// scalar path, which is where `a=(); ${${a[@]}:-d}` already answers
		// `d`.
		return []string{""}, true, false
	}
	// An inner that came to a *list* keeps its fields, and the outer half
	// then applies to each — `${${a[@]}}` is one field per element,
	// `${${a[@]}#x}` trims every one and `${(j: :)${(qkv)m[@]}}` joins them
	// all. The list-ness is a question about the inner's *shape* and not
	// about how many fields it happened to produce: measured,
	// `a=(hello); ${#${a[@]}}` is 1, the element count, where `${#${s}}` on
	// the same five characters is 5. nestedResultIsAList is that question,
	// and it is the one a subscript on the same inner already asks.
	return words, true, r.nestedInnerIsAList(e, words)
}

// nestedInnerIsAList reports whether the fields the inner came to stand for a
// list, asked of the inner as it will have been expanded — its own span,
// carrying any quoting inherited from the expansion around it.
//
// One place, because the answer decides two different things about the same
// expansion — whether a quoted outer joins, and whether `${#…}` counts
// elements or characters — and a second copy is how those two would come to
// disagree.
func (r *Runner) nestedInnerIsAList(e *syntax.ParamExpr, words []string) bool {
	inner, _ := r.nestedInnerSpan(e)
	if inner.Kind != syntax.ParamExp || inner.Param == nil {
		// A command substitution or an arithmetic one in the name position
		// is a *list* there, however few words it came to, and the field
		// count cannot say so — which is the half #1394 turned on. Measured
		// on zsh 5.9.2, 2026-09-12: `${#$(echo abc)}` is 1 and not 3, and
		// `${#$((6*7))}` is 1 and not 2, so one word is a list of one and
		// not a string.
		//
		// Quoted it is a string, because the quotes joined its fields before
		// anything here saw them: `print -r -- "${#$(echo abc)}"` is 3.
		return inner.Quoting == syntax.Unquoted
	}
	return r.nestedResultIsAList(inner.Param, words, inner.Quoting != syntax.Unquoted)
}

// nestedHold is one nested expansion's fields, kept between the two halves of
// a single span's expansion.
//
// The node key and the clearing at the top of expandAt are the invariant
// rather than the cheapest test that passes, and mutation says so: neither is
// observable on its own today, because every route that fills a hold falls
// through to the scalar path in the very next call and empties it. They are
// written down anyway for the reason expandingQuoting keeps its own pair —
// what they prevent is a value from the wrong pass of a loop, which is
// exactly the silent kind of wrong.
//
// expandAtList asks whether a nested expansion came to a list, which it can
// only answer by expanding the inner; where the answer is no, the span falls
// through to the scalar path, which wants the very same fields. The inner
// must run once — `${${(f)$(cmd)}}` runs its command a single time in the
// shell with the grammar, and the fields it produced are not recoverable from
// anything else — so the first half hands them to the second rather than
// asking again.
//
// Keyed on the node, so a hold left by one expansion cannot be read by
// another, and cleared both when it is read and at the top of every expandAt.
type nestedHold struct {
	node   *syntax.ParamExpr
	words  []string
	set    bool
	isList bool
	held   bool
}

// holdNested keeps a nested expansion's fields for the next reader of the
// same node in the same span.
//
// Every expansion of an inner leaves one, which is the half #1404 was
// missing. The hold was filled only by the list path, so the *earlier* reader
// — a conditional asking `testFires` whether its test fires — expanded the
// inner, threw the fields away and left the list path to run it again.
// `${${$(cmd):-d}}` ran its command twice for that reason, and a run is not
// recoverable from the value: a command substitution writes files, moves a
// counter and takes time.
func (r *Runner) holdNested(e *syntax.ParamExpr, words []string, set, isList bool) {
	r.nestedHeld = nestedHold{node: e, words: words, set: set, isList: isList, held: true}
}

// takeNested is the held fields for this node, once. Reading empties the
// hold: the handoff is between readers of one span, and each of them asks
// once, so a hold read twice with nothing put back would be a different
// expansion. Every reader goes through nestedWords, which fills it again.
func (r *Runner) takeNested(e *syntax.ParamExpr) ([]string, bool, bool, bool) {
	if !r.nestedHeld.held || r.nestedHeld.node != e {
		return nil, false, false, false
	}
	h := r.nestedHeld
	r.nestedHeld = nestedHold{}
	return h.words, h.set, h.isList, true
}

// expandingQuoting is how *this* expansion was written, where it stands in a
// word being expanded.
//
// A nested expansion's inner is expanded by the code that owns the inner
// word, which has no way to see the quotes around the whole thing — and
// quoting is exactly what decides whether an inner that came to a list joins.
// The span is already tracked, for the same reason `${(q)…}` needs it: see
// inWord, which saves and restores both halves.
//
// The node has to be the one that span holds, and the identity check is the
// point rather than a guard: a command substitution runs a whole program
// while the word around it is still the one being expanded, so a nested
// expansion reached from inside it — in a here-document body, say — would
// otherwise inherit the quoting of a word it is not in. Unquoted for
// everything that did not come through a word, which is what the routes
// with no word around them had before.
//
// Both halves are belt and braces, and neither is observable on its own
// today: every route into a nested expansion either runs inside the word
// that holds it or arrives with no word at all, and the kind test alone
// turns away the one shape that could carry a stale index — a substitution
// span, which is what a here-document inside a word is reached through. They
// are written as the invariant rather than as the cheapest test that passes,
// because the failure they prevent is silent: a value joined on IFS where
// the script asked for a field.
func (r *Runner) expandingQuoting(e *syntax.ParamExpr) syntax.Quoting {
	if r.expandingWord == nil || r.expandingSpan >= len(r.expandingWord.Spans) {
		return syntax.Unquoted
	}
	s := r.expandingWord.Spans[r.expandingSpan]
	if s.Kind != syntax.ParamExp || s.Param != e {
		return syntax.Unquoted
	}
	return s.Quoting
}

// nestedInnerSpan is the inner substitution as it will be expanded: its own
// span, carrying the quoting of the expansion around it where it was written
// with none, and the splitting policy that quoting implies.
func (r *Runner) nestedInnerSpan(e *syntax.ParamExpr) (syntax.Span, splitPolicy) {
	span := e.Inner.Spans[0]
	if span.Kind == syntax.ParamExp && span.Param != nil && span.Param.SplitFlags%2 == 1 {
		// An `=` a level down splits as an unquoted one does, whatever the
		// quoting around it: with `IFS=:` and `u=a::b:`, `"${(@)${=u}}"` is
		// the four words `a`, nothing, `b`, nothing in zsh 5.9.2, and with
		// `IFS=" "` and `v=" a  b "`, `"${(@)${=v}}"` is the two words `a`
		// and `b` — where `"${=v}"` at the top keeps its edges and is four.
		// The quoting still decides what the *outer* does with the fields:
		// `"${${=u}}"` joins them (#5312).
		span.Quoting = syntax.Unquoted
		return span, splitByDialect
	}
	if span.Quoting != syntax.Unquoted {
		// Written with quotes of its own, which is a different construct and
		// is why `${(@f)"$(cmd)"}` differs from the same characters without
		// them: quoted, the inner comes to one field and the flags split
		// that. Nothing to inherit.
		return span, splitNever
	}
	if q := r.expandingQuoting(e); q != syntax.Unquoted {
		span.Quoting = q
		return span, splitNever
	}
	return span, splitByDialect
}

// nestedInnerFields expands the inner and returns its fields, which is the
// whole of what both the plain shape and a subscript on it read. One place,
// so the two cannot expand it differently — or twice.
func (r *Runner) nestedInnerFields(e *syntax.ParamExpr) []string {
	var words []string
	// The inner is exactly one substitution span — the grammar admits nothing
	// else in that position — so this is the one-word pipeline's loop with
	// the loop taken out, and it keeps the fields that expandAt yields rather than
	// joining them the way expandWordNoSplit does. Whether those fields are
	// a list or one string is the caller's question: nestedWords refuses a
	// list and nestedResultIsAList decides it for a subscript.
	//
	// splitByDialect, the ordinary word's policy, because this position keeps
	// fields: a bare array name is the list here exactly as it is on a
	// command line, so `${${a}}` reaches the same answer `${${a[@]}}` does
	// rather than a joined string that looks like one field on purpose.
	//
	// Unless the expansion *around* it was quoted, in which case the inner
	// is expanded quoted as well and the fields it keeps are the ones
	// quoting keeps. Measured on zsh 5.9.2 with `a=(one two)`:
	//
	//	"${${a}}"       one two   the bare name joins, exactly as "$a" does
	//	"${${a}#o}"     ne two    so the operator sees the joined value
	//	"${#${a}}"      7         and a length measures it
	//	IFS=-; "${${a}[2]}"  -    the join is on IFS, not on a hard space
	//	"${${a[@]}[2]}" two       while `[@]` keeps its fields in quotes
	//
	// Which is not a rule of its own: it is what expandAt already does for
	// a quoted span, so the quoting is handed to it rather than reimplemented
	// here. An inner written with quotes of its own keeps them — that is a
	// different construct, and `${(@f)"$(cmd)"}` is the reason it exists.
	span, sp := r.nestedInnerSpan(e)
	carry := r.nestedCarriesLiveMarks(e)
	defer r.inWord(e.Inner)()
	r.expandingSpan = 0
	// What follows is read by the operator around it and not by the command
	// line, which is the whole of what expandingNestedInner decides — see the
	// field, which carries the measurement.
	prevInner := r.expandingNestedInner
	r.expandingNestedInner = true
	defer func() { r.expandingNestedInner = prevInner }()
	if parts, _, ok := r.expandAt(span, sp, true); ok {
		words = parts
	} else {
		text, split := r.expandSpan(span, sp, true)
		words = r.nestedInnerSplit(span, text, split)
	}
	// The marks come off once, whichever half produced the fields. The inner
	// is an operand rather than a field of the command line, so a `*` in its
	// value is a character the outer operator matches against and not a
	// pattern the shell is about to escape for someone: leaving them on
	// answered `${${v}}` on `a*b` with a backslash in it.
	if carry && !slices.ContainsFunc(words, holdsMarkCodePoint) {
		// A field holding a value's own U+FDEF is carried as text. See
		// Runner.subjectHoldsForeignMarks.
		r.markLiveWritten()
		r.marksWrittenFor = e
		words = liveMarkedFields(words)
	} else {
		words = unescapeAll(words)
	}
	if innerLetterSplitDropsItsEmpties(span) || r.unquotedInnerDropsItsEmpties(e, span) {
		// A letter split a level down with no `@` beside it leaves no empty
		// field, inside quotes as well: with `u=a::b:`, `"${(@)${(s.:.)u}}"`
		// is two words, `"${#${(s.:.)u}}"` is 2 and `"${${(s.:.)u}}"` is
		// `a:b` in zsh 5.9.2, where the same split written at the top in
		// quotes keeps its last empty field (#5312).
		//
		// And unquoted, a list's empty elements are gone before the outer
		// half reads anything — see unquotedInnerDropsItsEmpties.
		kept := words[:0]
		for _, w := range words {
			if w != "" {
				kept = append(kept, w)
			}
		}
		words = kept
	}
	return words
}

// nestedCarriesLiveMarks reports whether the pattern characters the inner of
// e leaves live are still live in what e comes to (#5640): e is the
// expansion the word loop is expanding, unquoted, and nothing around the
// inner makes new text of it. Measured 2026-10-03 on zsh 5.9.2 under -f, in a
// directory holding `xay` and `xby`, with `s=xQy`:
//
//	${${s:s/Q/?/}}  ${${${s:s/Q/?/}}}  ${${s:s/Q/?/}:-z}   xay xby
//	${(j:,:)${s:s/Q/?/}}  ${(q)…}  ${${s:s/Q/?/}:r}       xay xby
//	${${s:s/Q/?/}:u}  ${(U)${s:s/Q/?/}}    no matches found: X?Y
//	${(l:5:)${s:s/Q/?/}}                   no matches found:   x?y
//	t=x?y; ${${~t}}                         xay xby, any live character
//	${${s:s/Q/?/}#x}  ${${s:s/Q/?/}/y/y}  ${(e)${s:s/Q/?/}}  text
//	"${${s:s/Q/?/}}"  v=${${s:s/Q/?/}}     text
//
//	s=xQyy; ${${s:s/Q/?/}:0:3}  ${${s:s/Q/?/}:s/x?/z/}  xay xby
//
// Past a subscript only where it names positions with nothing to run; see
// Runner.positionSubscriptRunsNothing and Runner.markedScalarSubscript.
func (r *Runner) nestedCarriesLiveMarks(e *syntax.ParamExpr) bool {
	if r.liveMarksFor != e || r.inDoubleQuotedSpan() || e.Length ||
		e.Index != nil && !r.positionSubscriptRunsNothing(e) {
		return false
	}
	switch e.Op {
	case syntax.ParamNone, syntax.ParamDefault:
	case syntax.ParamSubstring:
		// A range counts a marked character as one, and a modifier list
		// written as one carries the marks. See markedUnits.
	default:
		return false
	}
	return !e.HasFlags || strings.Trim(e.Flags, liveReplacementFlags) == ""
}

// positionSubscriptRunsNothing reports whether a subscript names positions
// with an expression that has nothing to run — `[2]`, `[1,3]`, `[i+1,-1]` —
// which is the one shape a subscript on a nesting carries live characters
// through (#5653). It is read twice there, once for the characters and once
// for which of them were live (see Runner.markedScalarSubscript), so it may
// hold no search, no expansion, no assignment or step, and no parameter whose
// value is produced as it is read: `[RANDOM%3]` twice is two subscripts.
func (r *Runner) positionSubscriptRunsNothing(e *syntax.ParamExpr) bool {
	t := e.IndexText
	if e.IndexFlags != nil || len(e.Leading) > 0 || t == "" ||
		strings.Contains(t, "++") || strings.Contains(t, "--") {
		return false
	}
	for i := 0; i < len(t); {
		c := t[i]
		switch {
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i + 1
			for j < len(t) && (t[j] == '_' || t[j] >= 'a' && t[j] <= 'z' ||
				t[j] >= 'A' && t[j] <= 'Z' || t[j] >= '0' && t[j] <= '9') {
				j++
			}
			if r.DynamicParameter(t[i:j]) {
				return false
			}
			i = j
		case c >= '0' && c <= '9' || strings.IndexByte(" ,+-*/%()", c) >= 0:
			i++
		default:
			return false
		}
	}
	return true
}

// liveMarkedFields turns escaped fields into their text, with liveMark in
// front of each pattern character no backslash protected. See
// nestedCarriesLiveMarks.
func liveMarkedFields(fields []string) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		if !strings.ContainsAny(f, liveReplacementBytes) {
			out[i] = globUnescape(f)
			continue
		}
		var b strings.Builder
		start, open := 0, false
		for j := 0; j < len(f); j++ {
			switch c := f[j]; {
			case c == '\\':
				j++
			case c == ']' && !open:
				// The escaped form leaves a `]` with no live `[` before it
				// bare, since it is text either way: `${${:-"l[]o"}:s/[]//}`
				// is `lo`.
			case strings.IndexByte(liveReplacementBytes, c) >= 0:
				open = c == '[' || open && c != ']'
				b.WriteString(globUnescape(f[start:j]))
				b.WriteString(liveMark)
				b.WriteByte(c)
				start = j + 1
			}
		}
		if start < len(f) {
			b.WriteString(globUnescape(f[start:]))
		}
		out[i] = b.String()
	}
	return out
}

// unquotedInnerDropsItsEmpties says the inner of a nested expansion is a list —
// an array's elements, or what a letter split made — expanded without quotes,
// whose empty elements are therefore gone before the outer half reads it: its
// subscript, its operator and its flags alike. Measured on zsh 5.9.2
// (`/opt/homebrew/bin/zsh -f`, `LC_ALL=C`), 2026-10-02, with `b=(xyz "" y)`,
// `c3=("" x)`, `c2=("" "")` and `u=a::b` (#5412):
//
//	${${b[@]}[2]}          y      the second element of what is left
//	${${b[@]}[-2]}         xyz
//	${${c3[@]}[1]}         x
//	${${(@s.:.)u}[2]}      b
//	${${${b[@]}}[2]}       y      and a level further down as well
//	${${b[@]}[(i)y]}       2
//	${${b[@]}/#/p}         pxyz py  the operator never sees the empty
//	x${^${b[@]}}y          xxyzy xyy
//	${${c2[@]}[1]-z}       z      nothing left, so the element is unset
//	x=${${b[@]}[2]}        y      an assignment's value is unquoted too
//
// Quoted, the same inner keeps them: `"${${b[@]}[(i)y]}"` is 3. An `=` split's
// empty fields are the exception and stay either way — `IFS=:;
// ${${=u}[2]}` is empty — which is nestedElementsAreBare's other kind.
func (r *Runner) unquotedInnerDropsItsEmpties(e *syntax.ParamExpr, span syntax.Span) bool {
	return span.Quoting == syntax.Unquoted && r.nestedElementsAreBare(e) == nestedBareFromAList
}

// innerLetterSplitDropsItsEmpties says the inner of a nested expansion is a
// letter split — `s`, `f` or `0` — with no `@` beside it. See
// nestedInnerFields.
func innerLetterSplitDropsItsEmpties(span syntax.Span) bool {
	p := span.Param
	if span.Kind != syntax.ParamExp || p == nil {
		return false
	}
	return strings.ContainsAny(p.Flags, splitFlagLetters) && !strings.Contains(p.Flags, "@")
}

// nestedInnerSplit is the field splitting an inner substitution's *text* is
// subject to, which is the one thing the name position gets from the word
// around it.
//
// The position holds fields — a bare array name in it is the elements, not
// the join — and a substitution written there without quotes is a
// substitution like any other, so what it comes to is split on `$IFS` before
// the outer half ever sees it. Measured 2026-09-10 on zsh 5.9.2, where
// `printf` is the instrument and `echo` cannot see the difference:
//
//	printf "[%s]" ${$(printf "a b")}          [a][b]
//	printf "[%s]" "${$(printf "a b")}"        [a b]
//	f(){ print "b b"; print "a a"; print c; }
//	a=( ${(o)$(f)} ); print $#a               5
//	a=( ${(oj:-:)$(f)} ); print -r -- $a      b-b-a-a-c
//
// so the flags are handed five fields and not one string holding newlines —
// which is what `(o)` sorts and `(j)` joins. A shell that hands them one
// field sorts nothing and joins nothing, and every one of those spellings is
// then the value it started with. That is what left a completion dump's
// `autoload` line with no names on it (#1697): the line is built from
// `$^fpath/(${(o~j.|.)$(typeset +fm '_*')})(N:t)`, whose alternation is the
// join, and one field holding newlines is a pattern that matches no file.
//
// The quoted spelling is a different program and is already right: an inner
// with quotes of its own comes to one field, which is what
// nestedInnerSpan's splitNever says and what `${(@f)"$(cmd)"}` exists for.
// So the policy is the one that reached here rather than a fresh decision,
// and `split` is what expandSpan reports about *this* span — the axis for a
// command substitution and the axis for a parameter, asked where they
// differ rather than assumed to agree.

// A length does not change any of that, and the claim that it did was a
// measurement taken in one context and written down as a rule (#1703). With
// `f(){ printf "b  b\na a\nc\n"; }` — ten characters, five fields, nine
// once joined — measured again on zsh 5.9.2, 2026-09-12:
//
//	print -r -- "${#${(o)$(f)}}"   10   quoted: unsplit, so `(o)` sorts one
//	x=${#${(o)$(f)}}               5    unquoted: five fields, counted
//	printf '[%s]' ${#$(f)}         [5]  and the plain shape agrees
//
// So the split follows the quoting under a length exactly as it does without
// one, and there is nothing here for a length to say.
func (r *Runner) nestedInnerSplit(span syntax.Span, text string, split bool) []string {
	if split {
		ifs, set := r.ifs()
		return r.splitFieldsAsk(text, ifs, set)
	}
	if text == "" && span.Quoting == syntax.Unquoted && span.Kind != syntax.ParamExp {
		// An unquoted substitution that came to nothing is no field, the way
		// one on a command line is — and `split` cannot say so, because a
		// result with no separator in it is reported unsplit whether it is
		// empty or a word. Measured on zsh 5.9.2, 2026-09-12:
		// `printf '[%s]' ${#$(true)[@]}` is `[0]` and `${#$(true)}` is `[0]`,
		// where one empty field would have answered 1 to both.
		//
		// A *parameter* inner is left alone: an empty scalar there is one
		// field, and `s=''; ${#${s}[@]}` is 0 through the shape question
		// rather than through the field count.
		return nil
	}
	return []string{text}
}

// unescapeAll takes the glob marks off every field, for a caller that wants
// the text rather than a pattern.
func unescapeAll(fields []string) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = globUnescape(f)
	}
	return out
}

// sourceHold is what one expansion's parameter came to, kept for the other
// readers of the same node in the same span.
//
// An expansion asks its source more than once by design — a conditional asks
// testFires whether its test fires, the list path asks yieldsTheArray what it
// came to, and the scalar path then asks for the value behind both — and each
// of those was a **fresh read** of the parameter. That is invisible for a
// plain name and wrong everywhere a read costs something:
//
//   - a subscript is arithmetic and may move, so `a=(x y z); i=0;
//     echo "${a[i++]-D}"` left `i` at 4 and substituted the word, where bash
//     5.3.20 and ksh93u+ 2012 both answer `x` with `i` at 1. The word forms
//     read four times, the operator forms twice.
//   - a read through a name reference bash has warned about says the warning
//     once per read, so `${r-word}` said it twice where that shell says it
//     once (#3104).
//   - a `.get` discipline runs once per read, so `${x-D}` ran the hook twice
//     where ksh93u+ runs it once.
//
// One value per node per span, which is what both reference shells do: the
// expansion reads its parameter once and every operator works from that.
//
// The same shape as nestedHold above and for the same reason, with one
// deliberate difference: reading does **not** empty it. A nested expansion has
// one handoff between two readers; a source has as many readers as the
// expansion has questions, and a hold emptied by the first of them would leave
// the third reading again — which is the bug rather than a different one.
type sourceHold struct {
	node      *syntax.ParamExpr
	value     string
	set       bool
	subscript bool
	held      bool
}

// forgetSpanHolds lets go of what the last span's expansion held, which every
// road that starts reading a span has to do before it reads: a hold is keyed
// on the node, and a loop reaches the same node again with the parameter
// moved. expandAt does it for a word; patternSpan for a pattern's span.
//
// The second road was the one without it, and it held a pattern's value
// across a loop for as long as nothing else on the way round expanded a
// word: `x=a; for c in upper lower; do case $x in [[:$c:]]) …` matched
// `[[:upper:]]` twice, where every shell in the panel matches `lower` the
// second time. Unseen until an unquoted `$x` subject stopped going through
// expandAt, which is the plain-parameter shortcut (#6373).
func (r *Runner) forgetSpanHolds() {
	r.nestedHeld = nestedHold{}
	r.sourceHeld, r.subscriptHeld = sourceHold{}, subscriptHold{}
}

// keepingSpanHolds runs read, which expands the text **inside** a
// subscript, and gives the expansion around it back the holds it had.
//
// A subscript's own text is a span read inside another span's expansion, and
// every road that starts reading a span lets go of what the last one held —
// see forgetSpanHolds. That is right for the inner read and wrong for the one
// around it: `${x[ i++ ]:-d}` asks for its subscript from the operator's test
// and again from the expansion, and the hold is what makes those one read.
// Expanding the text between the brackets — which a subscript with a blank,
// a `$`, a quote, or anything but one plain literal needs — dropped it after
// the test had read, so the expansion evaluated `i++` a second time: measured
// 2026-12-25, `x=(a b c); i=0; echo ${x[ i++ ]:-d} $i` is `a 1` in bash
// 5.3.20, bash 3.2.57 and ksh93u+ and was `b 2` here, where `${x[i++]:-d}`
// was already `a 1` (#7649).
func (r *Runner) keepingSpanHolds(read func() string) string {
	nested, source, subscript := r.nestedHeld, r.sourceHeld, r.subscriptHeld
	text := read()
	r.nestedHeld, r.sourceHeld, r.subscriptHeld = nested, source, subscript
	return text
}

// holdSource keeps a parameter's source for the rest of this span.
func (r *Runner) holdSource(e *syntax.ParamExpr, value string, set, subscript bool) {
	r.sourceHeld = sourceHold{node: e, value: value, set: set, subscript: subscript, held: true}
}

// heldSource is what this node already came to in this span, if anything.
func (r *Runner) heldSource(e *syntax.ParamExpr) (value string, set, subscript, ok bool) {
	if !r.sourceHeld.held || r.sourceHeld.node != e {
		return "", false, false, false
	}
	h := r.sourceHeld
	return h.value, h.set, h.subscript, true
}

// subscriptHold is what one node's subscript came to, kept for the rest of
// the span. The value half is sourceHold above; this is the elements, which
// a subscript that is arithmetic would otherwise recompute — and `a[i++]`
// recomputed is a different element.
type subscriptHold struct {
	node  *syntax.ParamExpr
	elems []string
	ok    bool
	held  bool
	// before is subscriptBeforeTheFirst as the read left it.
	before bool
	// index is the number the read's arithmetic came to, where it came to
	// one. See subscriptIndexRecord.
	index subscriptIndexRecord
	// reread is Runner.bareSubscriptSecondReadRefuses's answer, once it
	// has been given: the second evaluation it stands for happens once per
	// expansion however many roads ask.
	reread rereadVerdict
}

// subscriptIndexRecord is the last number a subscript's arithmetic came to,
// with the text it was evaluated over, so that a reader asking what the read
// landed on does not evaluate the brackets again to find out. A nested
// subscript records first and the one around it records over it, so what is
// left when the read returns is the outer one's.
type subscriptIndexRecord struct {
	written, text string
	n             int
	ok            bool
}

// rereadVerdict is whether the second read of a bare subscript refused, and
// whether it has been asked at all.
type rereadVerdict uint8

const (
	rereadUnasked rereadVerdict = iota
	rereadQuiet
	rereadRefused
)

// holdSubscript keeps a subscript's elements for the rest of this span.
func (r *Runner) holdSubscript(e *syntax.ParamExpr, elems []string, ok bool) {
	r.subscriptHeld = subscriptHold{
		node: e, elems: elems, ok: ok, held: true, before: r.subscriptBeforeTheFirst,
		index: r.subscriptCameTo,
	}
}

// heldSubscript is what this node's subscript already came to in this span,
// if anything.
func (r *Runner) heldSubscript(e *syntax.ParamExpr) (elems []string, ok, held bool) {
	if !r.subscriptHeld.held || r.subscriptHeld.node != e {
		return nil, false, false
	}
	h := r.subscriptHeld
	r.subscriptBeforeTheFirst = h.before
	return h.elems, h.ok, true
}

// modifierSubjects is what a modifier list is applied to: the fields the
// expansion has where it stands.
//
// Measured on zsh 5.9.2, 2026-09-18 with `b=(/a/x.c /b/y.c 'p q')`, and the
// rule is the ordinary one about fields rather than anything a modifier
// decides:
//
//	${b:t}       x.c y.c 'p q'    three words, a tail each
//	"${b[@]:t}"  x.c y.c 'p q'    three still, because `[@]` keeps its fields
//	"${b:t}"     y.c p q          one word: the array joined, then one tail
//	"${b[*]:t}"  y.c p q          the same, which is what `[*]` is for
//
// So the third and fourth rows are not the modifier joining anything. The
// expansion is one field by the time it is asked, and the tail of
// `/a/x.c /b/y.c p q` is everything after its last slash.
//
// A quoted `"$@"` keeps its fields the way `"${b[@]}"` does, so its
// parameters are the subjects one at a time. Measured 2026-12-27 on zsh
// 5.9.3, `-f -c` with `X` as `$0` after `set -- p q r`, five runs a row
// (#7894): `"${@:u}"` is `P`, `Q`, `R` where `"${*:u}"` is `P Q R`, and
// `"${@:2:u}"` is `Q`, `R`.
func modifierSubjects(elems []string, e *syntax.ParamExpr, quoted bool, r *Runner) []string {
	if !quoted || wholeArrayFieldsSurvive(e, r) || r.flagKeepsFields(e) {
		return elems
	}
	return []string{strings.Join(elems, r.ifsFirst(r.ifs()))}
}

// quotedJoinDropsModifiers is Runner.joinedSliceDropsModifiers where the
// quotes join the list: quoted, and neither `[@]` nor `$@` keeping the
// fields. Unquoted, `${a[*]:1:u}` is `Q R` on `(p q r)` — the modifiers
// apply to each element (#7889).
func (r *Runner) quotedJoinDropsModifiers(
	elems []string, e *syntax.ParamExpr, quoted bool,
) (sliced []string, refused, handled bool) {
	if !quoted || r.flagKeepsFields(e) {
		return nil, false, false
	}
	return r.joinedSliceDropsModifiers(elems, e)
}

// wholeArrayFieldsSurvive reports whether a quoted expansion still has one
// field per element, which is `[@]` and nothing else.
func wholeArrayFieldsSurvive(e *syntax.ParamExpr, r *Runner) bool {
	return e.Index != nil && e.IndexFlags == nil &&
		r.subscriptAsWritten(e.Subscript()) == "@"
}

// DollarZeroName is the name `$0` answers with where nothing on the call
// stack answers ahead of it — see Runner.shellNameForZero.
//
// Exported for the dialect that publishes it as a parameter. bash's is
// `BASH_ARGV0`; see dialect/bash/shellparameters.go, which is the only
// caller of either of these.
func (r *Runner) DollarZeroName() string { return r.shellNameForZero() }

// SetDollarZeroName renames the shell as `$0` reads it, leaving Runner.Name
// and therefore every diagnostic's prefix alone.
//
// An empty name puts the shell back to answering with Runner.Name, which is
// what `unset` of the parameter leaves behind.
func (r *Runner) SetDollarZeroName(name string) { r.zeroNameOverride = name }

// replaceWhole is `${v/#%pat/rep}` in the dialect that reads the two anchors
// together: the replacement happens only where the pattern matches the whole
// value. Measured 2026-10-02 on zsh 5.9.2: with `x=two.c`, `${x/#%t*.c/X}` is
// `X`, with `x=atwo.c` it is the value unchanged, and `y=%two; ${y/#%two/X}`
// is `%two`; bash 5.3.20 and ksh93u+ read the `%` as the pattern's own first
// character, so the first is `two.c` and the last `X`. See
// Semantics.ReplacementAnchorsCombine (#5155).
//
// The longest match at the start is the whole value whenever the whole value
// matches, so this is the start anchor with every shorter match declined.
func (r *Runner) replaceWhole(value, pattern string, e *syntax.ParamExpr, held *listReplacement) string {
	if searchingFlag(e) {
		// Anchored at both ends, the match is the whole value or nothing,
		// so the shortest match is the whole value too. Measured 2026-10-03
		// on zsh 5.9.2: with `v=abc`, `${(S)v/#%*/X}` and `${(S)v//#%(*)/X}`
		// are `X`, where the start-anchored search this is read through
		// took the empty match at the front and left `Xabc` (#5151, a chunk
		// of D04parameter.ztst).
		whole := *e
		whole.Flags = strings.ReplaceAll(whole.Flags, "S", "")
		e = &whole
	}
	out := r.replaceWithReading(value, pattern, e, held)
	if !r.matchPatternR(pattern, value, patternInAWord) {
		return value
	}
	return out
}

// spansCopiedForTildes is w with its own copy of the spans where a literal in
// it holds a `~`, which is the one thing the tilde passes rewrite in place,
// and w itself otherwise.
func spansCopiedForTildes(w *syntax.Word) *syntax.Word {
	for _, sp := range w.Spans {
		if sp.Kind == syntax.Literal && strings.IndexByte(sp.Value, '~') >= 0 {
			c := *w
			c.Spans = slices.Clone(w.Spans)
			return &c
		}
	}
	return w
}

// readingQuotedText marks the expansions run until the returned call as part
// of a text read the way a double-quoted string is: a here-document body, or
// an arithmetic expression. See Runner.expandingRawText.
func (r *Runner) readingQuotedText() func() {
	saved := r.expandingRawText
	r.expandingRawText = true
	return func() { r.expandingRawText = saved }
}

// equalsMark opens a field whose first character is an `=` an operand wrote
// unquoted and a flag group kept as it was, which the word then reads as an
// `=cmd` head. Measured 2026-10-03 on zsh 5.9.2 under `-f`: `print -r -
// ${(q):-=}a` is `a not found`, as `=a` written there would be, while
// `${(q):-=}` alone prints `=` and `${(qq):-=}a` prints `'='a`. Only the
// flagged path at the head of a word sets it; see Runner.equalsHeadMark.
const equalsMark = "\ufded"

// equalsHeadMark is equalsMark where a flagged word at the head of its word
// opens on a live `=`, and nothing otherwise.
func (r *Runner) equalsHeadMark(head bool, v string) string {
	if head && r.liveMarkedHere() && strings.HasPrefix(v, liveMark+"=") {
		return equalsMark
	}
	return ""
}

// equalsHeadField reads a marked field as `=cmd`: the path where there is a
// name after the `=`, the refusal where none is found, and the field as it is
// where it is the `=` alone.
func (r *Runner) equalsHeadField(f string) []string {
	text := globUnescape(f)
	if len(text) < 2 || !r.ask(r.sem().EqualsExpansion, "`=cmd` expanding to a path") {
		return []string{text}
	}
	path, ok := r.equalsPath(text[1:])
	if !ok {
		if r.expandErr {
			return nil
		}
		return []string{text}
	}
	return []string{path}
}

// rangeSingleQuotesKept writes a substring range's single quotations back with
// their quotes on, because the range's expression is read with them there.
//
// Unanimous across the panel, measured 2026-10-04 with `x=abcdef` and
// `${x:'1'}`: bash 5.3.20 refuses `'1'` as `operand expected (error token is
// "'1'")`, zsh 5.9.2 as `illegal character: '`, BusyBox ash as an arithmetic
// syntax error, and ksh93u+ reads `'1'` as a character constant and answers
// the empty string from offset 49. This shell took the quotes off and answered
// `bcdef` in every dialect. A double quotation does come off — `${x:"1"}` is
// `bcdef` in bash and ksh93 alike — so only the single kind is restored.
//
// Run before rangeBackslashesRestored, which writes the backslashes it keeps
// back as single-quoted spans of its own: those were never quotations.
func rangeSingleQuotesKept(w *syntax.Word) *syntax.Word {
	quoted := false
	for _, sp := range w.Spans {
		if sp.Kind == syntax.Literal && sp.Quoting == syntax.SingleQuoted {
			quoted = true
			break
		}
	}
	if !quoted {
		return w
	}
	c := *w
	c.Spans = slices.Clone(w.Spans)
	for i, sp := range c.Spans {
		if sp.Kind == syntax.Literal && sp.Quoting == syntax.SingleQuoted {
			c.Spans[i].Value = "'" + sp.Value + "'"
		}
	}
	return &c
}

// rangeBackslashesRestored is a range operand with the backslashes the
// dialect leaves in the expression put back, as single-quoted text so nothing
// reads them again. See Semantics.RangeOperandBackslash.
func (r *Runner) rangeBackslashesRestored(w *syntax.Word) *syntax.Word {
	escaped := false
	for _, sp := range w.Spans {
		if sp.Kind == syntax.Literal && sp.Quoting == syntax.BackslashQuoted {
			escaped = true
			break
		}
	}
	if !escaped {
		return w
	}
	quoted := r.inDoubleQuotedSpan()
	var keeps func(c string) bool
	switch r.sem().RangeOperandBackslash {
	case RangeBackslashKeptBeforeText:
		keeps = func(c string) bool { return !strings.ContainsAny(c, "$`") }
	case RangeBackslashDoubleQuoteRules:
		keeps = func(c string) bool { return !strings.ContainsAny(c, "$`\"\\\n") }
	case RangeBackslashAsInTheWord:
		keeps = func(c string) bool { return quoted && !strings.ContainsAny(c, "$`\"\\\n") }
	default:
		r.ask(Unspecified, "what a backslash in a substring range leaves in its expression")
		return w
	}
	c := *w
	c.Spans = slices.Clone(w.Spans)
	for i, sp := range c.Spans {
		if sp.Kind == syntax.Literal && sp.Quoting == syntax.BackslashQuoted && keeps(sp.Value) {
			c.Spans[i].Quoting = syntax.SingleQuoted
			c.Spans[i].Value = "\\" + sp.Value
		}
	}
	return &c
}

// liveMarksFollow hands the word loop's live-mark slot from an expansion to
// the node it was rewritten to, so a `:s` replacement over a bare array or
// `$@` marks its pattern characters as `${a[@]:s/…/…/}` does. Measured
// 2026-10-03 on zsh 5.9.2, beside `xay` and `xby`: `a=(xQy); ${a:gs/Q/?/}`
// and `set -- xQy; ${@:s/Q/?/}` are `xay xby` (#5639). See liveMark.
func (r *Runner) liveMarksFollow(from, to *syntax.ParamExpr) {
	if r.liveMarksFor == from {
		r.liveMarksFor = to
	}
}

// plainTextFrom is the word's literal text from span/off on, as far as its
// leading run of literal spans reaches.
func plainTextFrom(spans []syntax.Span, span, off int) string {
	var b strings.Builder
	for i := span; i < len(spans); i++ {
		if spans[i].Kind != syntax.Literal {
			break
		}
		v := spans[i].Value
		if i == span {
			v = v[off:]
		}
		b.WriteString(v)
	}
	return b.String()
}

// yieldedSubscript is the subscript the name `${!a[sub]}` yields carries, in
// the dialect that yields a name: what the subscript resolved to rather than
// what was written. The expanded word with its quoting removed, and for an
// indexed array the index the arithmetic came to. Measured
// 2026-12-02 on ksh93u+ under `-c`, with `typeset -A a` and `typeset -a b`:
// `${!a[""]}` is `a[]`, `${!a["x y"]}` is `a[x y]`, `${!a[x"y"z]}` is
// `a[xyz]`, `${!a['y']}` is `a[y]`, `${!a[\"]}` is `a["]`, `${!b["1"]}` is
// `b[1]` and `${!b[1+1]}` is `b[2]`, where over an unset name, a scalar or an
// integer `${!s[1+1]}` stays `s[1+1]` (#7497).
//
// An empty key a table does not hold is the one subscript that does not come
// back as it resolved. Measured 2026-12-25 on ksh93u+ under `-c`, with
// `typeset -A a`:
//
//	program                                         ksh93u+
//	echo "${!a[""]}" "${!a[""]:-d}" "${!a[""]-d}"   a[(null)] a[(null)] a[(null)]
//	e=; echo "${!a[$e]}"                            a[(null)]
//	a[k]=1; echo "${!a[""]}"                        a[(null)]
//	a[""]=1; echo "${!a[""]}" "${!a[""]:-d}"        a[] a[]
//	a[""]=; echo "${!a[""]}"                        a[]
//	echo "${!a[""]=x}"                              a[]
//	echo "${!a[" "]}" "${!a[x]}"                    a[ ] a[x]
//	echo "${!u[""]}", u unset                       u[]
//
// So the key's presence decides, not the operator: rows one and four hold
// the empty key fixed and differ only in whether the table holds it, and
// `${!a[""]=x}` is `a[]` because the store has made the key by the time the
// name is yielded. A key that is not empty, and a name that is no table,
// keep the text. An indexed array's empty subscript is not this: ksh93u+
// yields bytes from no initialized buffer there (`b\\`, `b\00`), and ours
// keeps the `b[0]` the arithmetic came to (#7562).
//
// No axis of its own: only the dialect whose indirection yields a name
// reaches this function (Semantics.IndirectionYieldsName), so there is no
// second column for the spelling to disagree with — the reason
// interp/indirectalternate.go gives for the operators behind the same `!`.
func (r *Runner) yieldedSubscript(base string, sub *syntax.Word) string {
	text := r.subscriptText(sub)
	if text == "" && r.assocDeclared(base) {
		if a, ok := r.assocFor(base); ok {
			if _, held := a[""]; !held {
				return "(null)"
			}
		}
	}
	if !r.arrayDeclared(base) {
		return text
	}
	if n, ok := r.subscriptIndex(text); ok {
		return strconv.Itoa(n)
	}
	return text
}
