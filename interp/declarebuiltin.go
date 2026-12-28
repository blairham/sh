// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"context"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/blairham/sh/syntax"
)

// `declare` and `typeset`, which give a name an attribute as well as a value.
//
// Which of the two a shell has is a dialect's answer and not an axis: dash
// has neither, ksh93 has `typeset` alone, and bash and zsh have both under one
// implementation. So they are registered through the extension seam, the same
// way ksh93 registers `source` and takes `local` away.
//
// The attributes are the interesting half. `-r` and `-x` are `readonly` and
// `export` spelled differently and share their machinery, but `-i` is a
// property of the *name* that changes what a later assignment means:
//
//	declare -i n; n=5+2   → 7, because the value is evaluated
//	n=5+2                 → the four characters, because it is not
//
// That is why an attribute has to be recorded against the name rather than
// applied once at the point of declaring it.

// declareFlags is what a declaration asks for.
type declareFlags struct {
	integer bool
	// base is the output base `-i16` or `-i 16` named, and baseNamed says
	// one was written at all — 0 is a base a shell will take and render
	// plain, so the two cannot be one field.
	base      int
	baseNamed bool
	// refusedBase is a base the dialect will not spell, as it was written,
	// held back rather than refused where it was read. Whether it is refused
	// at all is decided by the operands: measured 2026-10-16 on zsh 5.9.2,
	// `typeset -i 0` and `typeset -i99` with no name are the integer listing
	// at 0, `typeset -i0 x y` is `invalid base` once per name at 1 with
	// neither declared, and a later number or letter that takes the base
	// away first — `typeset -i0 -i16 x`, `typeset -i0 -F 3 x` — declares at
	// 0 with no complaint (#6810). See Runner.refuseAHeldBase.
	refusedBase string
	// float is `-F` where that letter is a float's precision rather than
	// bash's function listing, and precision is the number written after it
	// — `typeset -F 3 x` — with precisionNamed saying one was written at
	// all. Three digits and no digits are different declarations and zero is
	// a number a script may write, so the two cannot be one field, the same
	// way base and baseNamed cannot.
	float bool
	// floatExponent is which of the two float letters was written: `E`
	// rather than `F`. A field of its own because the letter chooses a
	// *format* and not only a number — see interp/floatformat.go — and the
	// two letters otherwise declare the same attribute.
	floatExponent  bool
	precision      int
	precisionNamed bool
	// widthLetter is `L`, `R` or `Z` where the dialect gives those letters a
	// width, and width/widthNamed are its number under the same split
	// precision and precisionNamed are under. The letter is kept rather than
	// three bools because a name carries one of the three and the listing
	// has to write back which — see fieldwidth.go.
	//
	// widthZeroFill is the `Z` letter where it **rides on** one of the other
	// two rather than being a third of them, which is the reading
	// Semantics.DeclareZeroFillLetter records for ksh93: there a name
	// carries a justification and a fill at once and the listing writes both
	// — `typeset -Z 4 -R 4 d=0007`.
	widthLetter   byte
	widthZeroFill bool
	// widthConflicted is a pair of width letters this dialect answers by
	// giving the name neither — see
	// interp.WidthJustificationConflictLeavesNoWidth. A field rather than
	// the zero widthLetter on its own, because the two states differ: no
	// letter written leaves whatever the name had, and a conflict has to
	// stay empty however many letters follow it.
	widthConflicted bool
	width           int
	widthNamed      bool
	// justificationWidth and justificationNamed are the last number an `L`
	// or an `R` carried, which is a second pair rather than a reuse of the
	// one above because the column that combines the fill with a
	// justification takes the *justification's* number and not the last one
	// written — `typeset -L5 -Z3` is `typeset -L5 -Z5` there. See
	// Runner.declaredWidthNumber.
	justificationWidth int
	justificationNamed bool
	readonly           bool
	export             bool
	assoc              bool
	array              bool
	// emptiedArray is the array letter as a valueless subscripted operand
	// gives it in the column that reads the brackets, where they named an
	// element past the first: the array declared is the kind that has held
	// an element, if it is left holding none (attrHeldAnElement). Set by
	// valuelessSubscriptedOperand and read by markDeclaredCompound (#6490).
	emptiedArray bool
	// compoundVar is `-C`, ksh93's compound-variable letter: a fourth kind
	// beside the scalar and the two arrays. Its own field rather than a
	// third value of a container enum because it is not a container — the
	// name holds no elements, it holds *names*, and what the letter declares
	// is how the parent reads, lists and enumerates. See
	// interp/compoundvariable.go.
	compoundVar bool
	lower       bool
	upper       bool
	capital     bool
	global      bool
	hidden      bool
	// plusAlone says the last option word was a bare `+` rather than a
	// letter carrying that sign. The two are different requests and only
	// this one is a listing — see the bare-sign branch in parseDeclareFlags,
	// and Runner.refusePrivateDeclaration for the row that needs them apart.
	plusAlone bool
	// minusAlone is the same record for a bare `-`, which in one dialect is a
	// listing of its own rather than the bare word's — see
	// Semantics.SignAloneListingCarriesAttributeWords.
	minusAlone bool
	// wordSigns is the sign of each option word that carried letters, in
	// order. The function letter is in no letter run (see letters), so a line
	// whose signs differ only on an `f` word is told apart here. Read by
	// blockALaterPlus.
	wordSigns string
	// plusBlocked says a plus word on this line was read as a minus one by
	// blockALaterPlus. The line still declares nothing for a valueless
	// operand over a name with no binding. See Runner.blockALaterPlus.
	plusBlocked bool
	// hide is the sign of the last `h` letter written and hideNamed says one
	// was written at all — the hide-in-scope attribute, which is a tri-state
	// and not a bool: `-h` sets it, `+h` takes it off, and a declaration with
	// neither inherits whatever the name it shadows already carried. Absent
	// and off are different declarations, so the two cannot be one field.
	// See hideinscope.go.
	hide      bool
	hideNamed bool
	// hideString and hideStringNamed are the *other* reading of the same
	// letter: a string argument this shell records nowhere, which may ride
	// on the letter or arrive as the next word. hideString says the letter
	// was written under that reading and hideStringNamed says its argument
	// has already been found. See Semantics.DeclareHideInScopeLetter.
	hideString      bool
	hideStringNamed bool
	unique          bool
	// traced is the `t` letter: an attribute the name carries, that every
	// listing writes back, and that nothing else in this engine reads. See
	// attrTraced.
	traced bool
	// inherit is the `I` letter: this declaration's fresh binding takes the
	// value and the attributes of the name at the enclosing scope rather
	// than starting empty. The per-declaration spelling of what one shell's
	// `localvar_inherit` asks for wholesale — see
	// Runner.LocalInheritsTheOuterValue, which is the same request and is
	// read beside this.
	//
	// One bool and no sign, which is measured rather than an omission: that
	// shell reads `+I` as the same request, so `local +I v` inherits in a
	// shell with the option off exactly as `-I` does. There is no spelling
	// that turns inheritance *off* for one declaration.
	inherit bool
	// private is the `P` letter: the binding this declaration makes is one a
	// deeper function frame reads past. The per-declaration spelling of what
	// the `private` word asks for — see interp/privatescope.go, and note
	// that the word and the letter are the *same* request rather than two,
	// so both end up here.
	//
	// One bool and no sign, for the reason `inherit` has one: the plus form
	// is the same request in the one shell that spells the letter.
	private bool
	// nameref is the `n` letter: the name being declared is a **reference**
	// to another parameter rather than a parameter of its own, and the value
	// on the operand is the name it points at. Its own field rather than a
	// value of a container enum for the reason compoundVar has one — what
	// the letter declares is not a kind of store but where every later read
	// and write lands. See interp/nameref.go.
	nameref bool
	// namerefOff records the sign of the *last* `n` letter the command
	// carried, which `nameref` alone cannot say: under a plus the letter
	// takes the reference **off**, which is a declaration of its own and not
	// the absence of one. Same split readonlyOff already draws for `r`.
	//
	// What it does is measured and unanimous — see namerefAttributeRemoved.
	namerefOff bool
	tie        bool
	// typeName is the name that rode on the `T` letter in the dialect that
	// reads it as a *type* — `typeset -TPt v` — and typeNamed says one was
	// written at all. The two cannot be one field for the reason
	// mappingName and mappingNamed cannot: an attached name and a name taken
	// from the first operand are indistinguishable afterwards, and only one
	// of them shortens the operand list. See interp/declaretype.go.
	typeName  string
	typeNamed bool
	function  bool
	// functionOff is the sign of the `f` letter, which decides what the
	// function form *writes* rather than whether it is the function form at
	// all: `typeset -f +m 'p*'` writes bodies and `typeset +f -m 'p*'`
	// writes names, so the sign of the word the `m` rode in on decides
	// nothing here. See declareMatching.
	functionOff bool
	// funcNamesOff is the same for the `F` letter, and it exists for the
	// same reason: under a plus that letter is not a listing at all in the
	// one dialect that spells it, it is the function attribute being taken
	// off — which leaves the bare word. See the plus branch in declareNames.
	funcNamesOff bool
	funcNames    bool
	// functionMinus and functionPlus are whether either function letter, `f`
	// or `F`, was written anywhere on the line under that sign — which is
	// what the dialect that reads the plus as taking the attribute off
	// decides by, rather than by the last sign. See
	// Runner.functionLineUnderBothSigns.
	functionMinus, functionPlus bool
	remove                      bool
	print                       bool
	// matching is the `m` letter — the operands are patterns rather than
	// names — and matchNames is its sign, which chooses between the two
	// listings it has: `-m` writes each match's value and `+m` writes each
	// match's attributes and name. Recorded with its sign for the reason
	// `hide` is: the two signs are different commands rather than one
	// command and its undo. See declarematching.go.
	matching   bool
	matchNames bool
	// mapping is the `M` letter in the dialect that reads it as a *character
	// mapping* — see interp/declaremapping.go and
	// Semantics.DeclareMappingLetter. mappingName is the name, and
	// mappingNamed says it was written attached to the letter rather than
	// left to the first operand: the two are indistinguishable afterwards
	// and the operand list has to be shortened for one and not the other.
	mapping      bool
	mappingName  string
	mappingNamed bool
	// endedOptions records a `--` word. The mapping letter is the one reading
	// that has to know: `typeset -M -- mf` takes no name from the operands
	// there, so the name is missing and the line is refused, where the same
	// line without the dashes reads `mf` as the mapping.
	endedOptions bool
	// added records that some letter was written in a *minus* word, which is
	// what tells a declaration apart from a listing under `-m`. zsh's rule is
	// per letter and not per word — `typeset +mx 'p*'` lists the exported
	// names matching and `typeset -m +x 'p*'` takes the attribute off them —
	// so the sign of the last option word cannot answer it and `remove`
	// is not the field to ask.
	added bool
	// integerForced records that the *name* the command was called by is
	// what asked for the integer attribute, so a plus form on the same line
	// cannot take it off again. It is `integer` in ksh93, where the word
	// carries the type itself — see Semantics.IntegerNameForcesTheAttribute,
	// which is where the other reading lives.
	integerForced bool
	// exportForced records that the *name* the command was called by is what
	// asked for the export attribute, so a plus word on the same line cannot
	// take it off again. It is `export` in the dialect whose `export` reads
	// the declaration letters — the word carries the attribute itself, the
	// way `integer` carries the type — and the letter that spells it is one
	// that dialect refuses outright, so nothing else could have written it.
	// See Semantics.ExportOptions and integerForced just above, which is the
	// same reading for the same reason.
	exportForced bool
	// readonlyOff records the sign of the *last* `r` letter the command
	// wrote, rather than the sign of its last option word, because those are
	// not the same question and the letter is the one that decides.
	// `typeset -r +x n` freezes n in all three shells that spell both
	// letters — measured 2026-09-07 — and reading the word's sign made it a
	// request to *unfreeze*, which is a refusal where the shells say nothing.
	//
	// Mixed signs on the letter itself are a third question and the panel
	// gives it three answers: `typeset -r +r n` leaves n writable in bash
	// and zsh and freezes it in ksh93, and `typeset +r -r n` freezes it in
	// zsh alone. Last occurrence wins here, which is zsh's rule exactly and
	// bash's in the shape a script would write; the disagreement is recorded
	// rather than modeled, as no script writes both signs of one letter on
	// one line.
	readonlyOff bool
	// integerOff records that an `i` was written in a *plus* word, as
	// against a plus word that carried some other letter. Only the explicit
	// spelling may cancel a forced attribute, so the two have to be told
	// apart: `integer +x n` is still an integer in both shells that have the
	// word, and `integer +i n` is one in only one of them.
	integerOff bool
	// globalOff records a `g` written under a plus. It makes no binding
	// global and it is not the default either: under `-m` it is what asks
	// for local copies of the matches. See declareMatchingKept.
	globalOff bool
	// signDecided records that the *builtin's name* has already settled
	// whether this line removes the integer attribute, so the letters must
	// not be read again. `integer +i n` reaches it: the plus form removes
	// nothing under that name in one dialect, which is a fact about the word
	// and not about the sign the letter carries — see
	// Semantics.IntegerPlusFormTakesAttributesOff.
	signDecided bool
	// inert records that a letter out of Semantics.DeclareOptionsWithoutEffect
	// was read. Nothing consults it as an attribute; it exists so that a
	// declaration carrying only such a letter is not mistaken for the bare
	// word, whose listing is a different command entirely — `typeset -F`
	// answering with the whole variable table is the one thing worse than
	// refusing the letter (#1037).
	inert bool
	// letters is every option letter the line carried, in the order it was
	// written and with the `f` that names the function table left out.
	//
	// Only one reader, and it is a seam rather than an attribute: a `-f`
	// declaration whose letters mark a name to be defined later hands them
	// straight to the dialect, because which of them mean anything there is
	// that shell's vocabulary and not this package's. See
	// Runner.SetFunctionMarkedUndefined and
	// Semantics.FunctionLettersThatMarkUndefined.
	//
	// Cleared by withoutMatching, with the rest of "what else did this line
	// say": every caller of that comparison is asking whether anything but
	// the sign was written, and a record of the letters is not a second
	// answer to it.
	letters string
	// letterSigns is the sign each letter of `letters` was written with,
	// one byte per letter and in the same order: `-` or `+`.
	//
	// A parallel string rather than a map because declareFlags is compared
	// with `==` — see withoutMatching — and a map field would make it
	// uncomparable. Appended in lockstep with `letters` in the one place
	// that grows either, so the *n*th rune of one is the *n*th byte of the
	// other however wide the rune is.
	//
	// It exists because a letter's own last sign is a question the sign of
	// the *word* cannot answer, and two readers need it: which marking
	// letters a `-f` line refuses under a plus (see
	// Diagnostics.MarkingLettersUnderPlus) and whether a narrowed function
	// listing names its functions rather than writing them out. Measured
	// 2026-09-12 on zsh 5.9.2, `typeset -fu +u nm` is `invalid option(s)`
	// where `typeset +fu -u nm` marks — the same two words the other way
	// round — and `typeset -f +U` names the U-marked functions where
	// `typeset -fU` writes their bodies.
	letterSigns string
}

// lastSign reports the sign the letter was last written with and whether it
// was written at all. Last occurrence wins, which is the rule `readonlyOff`
// already records for the `r` letter and is measured here too.
// withoutLetter is f with every writing of one letter taken out of the
// record of what the line said.
func (f declareFlags) withoutLetter(c rune) declareFlags {
	var letters, signs strings.Builder
	i := 0
	for _, got := range f.letters {
		if got != c {
			letters.WriteRune(got)
			if i < len(f.letterSigns) {
				signs.WriteByte(f.letterSigns[i])
			}
		}
		i++
	}
	f.letters, f.letterSigns = letters.String(), signs.String()
	return f
}

// asFunctionListing is f reading as a `functions NAME…` listing.
func (f declareFlags) asFunctionListing() declareFlags {
	f.function = true
	f.functionOff = false
	return f
}

func (f declareFlags) lastSign(c rune) (plus, written bool) {
	i := 0
	for _, got := range f.letters {
		if got == c && i < len(f.letterSigns) {
			plus, written = f.letterSigns[i] == '+', true
		}
		i++
	}
	return plus, written
}

// letterOff reports whether the letter c comes off on this line: its own sign,
// and not the sign of the line's last option word, which is what f.remove
// holds. `declare +t -x s` takes `t` off and adds `x` in bash 5.3.20 and zsh
// 5.9, where reading the last word's sign added both (#5673). A letter not
// written, or a sign the builtin's name settled, falls back to the word's.
func (f declareFlags) letterOff(c rune) bool {
	if f.signDecided {
		return f.remove
	}
	if plus, written := f.lastSign(c); written {
		return plus
	}
	return f.remove
}

// lettersOff is letterOff for a family of letters that make one attribute
// between them — the width letters `LRZ`, the float letters `EF` — read off
// the last of them written. `typeset -L 3 +x s` justifies and `typeset +Z 3 -x
// s` does not in zsh 5.9.2, where the last word's sign did the opposite of
// both (#5673).
func (f declareFlags) lettersOff(set string) bool {
	if f.signDecided {
		return f.remove
	}
	off, written := f.remove, false
	for i := 0; i < len(f.letters) && i < len(f.letterSigns); i++ {
		if strings.IndexByte(set, f.letters[i]) >= 0 {
			off, written = f.letterSigns[i] == '+', true
		}
	}
	if !written {
		return f.remove
	}
	return off
}

// onlyTakesAttributesAway reports whether every attribute letter this
// declaration wrote was written under a **plus**.
//
// Such a line leaves the name carrying nothing, so it is not "a declaration
// that named an attribute" for the one question that phrase decides: whether
// the letter is itself the record that the name exists. `declare -i n` needs
// no bare record because every listing writes `declare -i n` for it — the
// letter is the record. `declare +i n` writes no letter, so without a record
// of its own the name stops existing at the moment its last attribute is
// taken off.
//
// Measured 2026-09-23 on bash 5.3.20 from a script file, `declare -p` behind
// each, every row over a name holding **no value**:
//
//	declare -x n; declare +x n        declare -- n
//	declare -i n; declare +i n        declare -- n
//	export n; export -n n             declare -- n
//	export n; f(){ declare +x n; }    declare -- n   inside the function
//
// So the name survives the removal in every shape, and this shell lost it in
// every shape: `declare: n: not found` at 1, which is what it says about a
// name it has never heard of (#4163).
//
// The letters rather than the flag fields, because the sign belongs to the
// letter it was written against: `typeset +r -i n` takes the freeze off and
// adds the integer attribute, and that line does name one.
func (f declareFlags) leavesAnAttribute() bool {
	var some bool
	for i, c := range f.letters {
		// The scope and listing letters are not attributes and say nothing
		// about what the name carries — the same reading withoutMatching
		// takes of the inheritance letter one field along. `-g` in
		// particular: no listing filters on it and no `declare -p` ever
		// prints a `g`, so a valueless `declare -g v` is a bare declaration
		// and brought no name into being here at all.
		if c == 'g' || c == 'I' || c == 'm' || c == 'p' {
			continue
		}
		if i < len(f.letterSigns) && f.letterSigns[i] == '+' {
			continue
		}
		some = true
	}
	return some
}

// letterMissingOnAFunctionLine reports the first letter of `refused` this
// line wrote under a **minus**, which is the sign that asks for the facility
// rather than taking it away. Zero when none was.
//
// The mirror of markingLetterUnderPlus, and beside it rather than folded into
// it: the two ask about opposite signs and the answer to one is not the
// negation of the other, a letter that was never written at all being neither.
// See Diagnostics.UnimplementedOptionLettersOnAFunctionLine.
func (f declareFlags) letterMissingOnAFunctionLine(refused string) (rune, bool) {
	for _, c := range refused {
		if plus, written := f.lastSign(c); written && !plus {
			return c, true
		}
	}
	return 0, false
}

// markingLetterUnderPlus reports the first letter of `refused` whose own last
// sign was a plus. Empty when none was, which is every ordinary line.
func (f declareFlags) markingLetterUnderPlus(refused string) (rune, bool) {
	for _, c := range refused {
		if plus, written := f.lastSign(c); written && plus {
			return c, true
		}
	}
	return 0, false
}

// markingLettersWritten is the marking letters this line carried, in the
// order they were written and each at most once, together with whether any of
// them was written under a plus.
//
// The set is what narrows a function listing with no operands, and the sign
// is what decides between the two shapes it has. Measured 2026-09-12 on zsh
// 5.9.2 with `f1` autoloaded plainly and `f2` with `-U`:
//
//	functions -u      both bodies      functions -U      f2's body
//	functions +U      the name f2      functions -uU     both bodies
//	functions -u +U   both names       typeset -f +U     the name f2
//
// So the letters are a union and any one of them under a plus makes the
// listing a list of names — neither of which the sign of the last option
// word answers, since `functions +U -u` names them too.
func (f declareFlags) markingLettersWritten(marking string) (letters string, plus bool) {
	for _, c := range marking {
		gotPlus, written := f.lastSign(c)
		if !written {
			continue
		}
		letters += string(c)
		plus = plus || gotPlus
	}
	return letters, plus
}

// declareOptionLetters is the set `declare` and `typeset` read where the
// dialect has not answered — the letters the substrate implemented before
// they were a question.
const declareOptionLetters = "aAiprx"

// parseDeclareFlags reads the leading option words of a declaration builtin,
// against the letters the dialect gives it. The parse is the one these
// builtins have always had rather than the shared reader's, because `+i`
// removes what `-i` adds and no other builtin spells an option with a plus.
//
// A letter outside the set goes through the shared refusal, so a letter the
// dialect has and this shell does not is named as missing rather than as
// unknown, in the dialect's words.
func (r *Runner) parseDeclareFlags(name string, args []string, known string) (rest []string, f declareFlags, code int) {
	args = r.minusWordsUnderALeadingPlus(args)
	if r.unspecified {
		return nil, f, r.status
	}
	i := 0
	// pending is the letter an option word left waiting for a number,
	// because the number may arrive as the next word — `typeset -i 16 n=255`
	// and `typeset -F 3 x=1.5` — where it is indistinguishable from a name
	// until this says otherwise. Zero is no letter waiting, which is what a
	// number-taking letter having been satisfied means as much as one never
	// having been written: `typeset -F 3 4 x` is `not an identifier: 4` in
	// both shells with the attribute, so one number ends the wait.
	var pending byte
	for ; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			i++
			f.endedOptions = true
			break
		}
		if a == "-" || a == "+" {
			// A sign on its own is an option word carrying no letters, and
			// it is a *listing* rather than a declaration: measured
			// 2026-09-10, `typeset -` writes the whole parameter table with
			// values and `typeset +` writes the same table's attribute words
			// and names, which is exactly what the sign means everywhere
			// else on this builtin. `functions +` is the same word reaching
			// the function table (#1576).
			//
			// Read here rather than in the letter loop because the loop
			// walks `a[1:]`, which is empty: a word with no letters would
			// leave the sign unread and fall through to the operands, where
			// `+` becomes a name nobody may declare. That is bash's answer
			// and it is bash's for a reason — see
			// Semantics.SignAloneIsAnOptionWord, which the three shells with
			// the builtin do not agree on.
			if !r.readASignAlone(a, &f) {
				if r.unspecified {
					return nil, f, r.status
				}
				break
			}
			// **And the sign ends the option scan**, which is the half #5040
			// is about. It had been read as an option word and then skipped,
			// and the two readings agree wherever nothing but operands
			// follows it — which is every shape the axis was first measured
			// from. They part on an option word *behind* the sign, and there
			// the reference makes it an operand:
			//
			//	typeset - -r x=1   zsh 5.9.2  not valid in this context: -r
			//	                   ksh93u+    typeset: -r: invalid variable name
			//	typeset + -r x=1   the same in both
			//	typeset -a - -x q  the same in both, so it ends a scan that
			//	                   has already read letters
			//
			// bash is the third column and never arrives, because a bare sign
			// is a *name* there — which is what the axis above has just
			// asked. So **no column separates "taken" from "ends"**: every
			// dialect that reads the sign as an option word also stops
			// reading options at it, and one answer serves both.
			//
			// `f.endedOptions` is deliberately *not* set. That field is
			// `--`'s alone and the one thing that reads it is the `-M`
			// mapping name; whether a sign does the same for `-M` is
			// unmeasured, so the scan stops here without claiming it.
			i++
			break
		}
		if len(a) < 2 || (a[0] != '-' && a[0] != '+') {
			if pending != 0 && isAllDigits(a) && !r.literalOperands[a] {
				// The detached spelling: the word after the letter is its
				// number and not the first name. Consumed here, which is
				// also what keeps it away from the operand name check — a
				// `3` that is a precision was never an operand, and reading
				// it as one is what made a plugin loader's `typeset -F 3
				// SECONDS=0` complain once per plugin (#1453).
				if !r.readOptionNumber(name, &f, pending, a) {
					return nil, f, r.status
				}
				pending = 0
				continue
			}
			if r.unspecified {
				return nil, f, r.status
			}
			break
		}
		if r.arrayLetterMakesTheWordAName(a) {
			// The word is an operand, letters before the `a` and all — see
			// arrayLetterMakesTheWordAName.
			break
		}
		if r.unspecified {
			return nil, f, r.status
		}
		attached := false
		if word, code, handled := r.attachedNumberBeforeMoreLetters(name, &f, a, known); handled {
			// `-Z3x`: a number on a letter with more of the word behind it.
			// See attachedNumberBeforeMoreLetters. The letters left are read
			// as a word of their own, so a number-taking letter among them
			// still takes a detached number: ksh93 consumes the `4` of
			// `typeset -Z3L 4 s=7` rather than naming it.
			if code != 0 || r.unspecified {
				return nil, f, code
			}
			a = word
		} else if letter, digits, ok := r.attachedOptionNumber(a, known); ok {
			// `-i16` and `-F3`, where the number rides on the letter. Read
			// here rather than in the letter loop, which would otherwise
			// reach the `1` and call it an unknown option — a true statement
			// about a letter the script never wrote.
			if !r.readOptionNumber(name, &f, letter, digits) {
				return nil, f, r.status
			}
			a, attached = a[:len(a)-len(digits)], true
		}
		if r.unspecified {
			return nil, f, r.status
		}
		// `+i` removes the attribute where `-i` adds it, which is the one
		// place a shell spells an option with a plus.
		f.remove = a[0] == '+'
		f.wordSigns += a[:1]
		var status int
		var refused bool
		if pending, status, refused = r.readDeclareLetters(name, &f, a, args[i:], known, attached); refused {
			return nil, f, status
		}
	}
	r.blockALaterPlus(&f)
	r.aLetterUnderBothSigns(&f)
	r.rankTheNumericLetters(&f)
	rest = args[i:]
	if code := r.refuseAHeldBase(name, f, rest); code != 0 {
		return nil, f, code
	}
	if f.refusedBase != "" {
		// A listing, so the base it named is nobody's.
		f.base, f.baseNamed, f.refusedBase = 0, false, ""
	}
	if code := r.refuseTheReferenceLetterInCompany(name, f); code != 0 {
		return nil, f, code
	}
	if code := r.refuseAFunctionLineLetter(name, f, rest); code != 0 {
		return nil, f, code
	}
	return rest, f, 0
}

// readDeclareLetters reads the letters of one option word a, onto f. words is
// the rest of the line from a on, and attached says a number already rode on
// the word's letter. It answers the letter left waiting for a number as the
// next word, or zero; or refused, with the status the parse ends on. See
// parseDeclareFlags.
func (r *Runner) readDeclareLetters(
	name string,
	f *declareFlags,
	a string,
	words []string,
	known string,
	attached bool,
) (pending byte, code int, refused bool) {
letters:
	for at, c := range a[1:] {
		if strings.ContainsRune(r.diag().UsageOnlyLettersOnAFunctionLine[name], c) &&
			(f.function || optionWordsHoldLetter(words, 'f')) {
			// A letter that is a misuse of a function line rather than
			// a missing option: the bare usage block, wherever on the
			// line the `f` was written. See the field.
			r.builtinUsageLine(name)
			return 0, orDefault(r.diag().BuiltinBadOptionStatus, 2), true
		}
		if !strings.ContainsRune(known, c) {
			return 0, r.refuseOption(name, a, known), true
		}
		f.added = f.added || !f.remove
		if c != 'f' {
			f.letters += string(c)
			sign := byte('-')
			if f.remove {
				sign = '+'
			}
			f.letterSigns += string(sign)
		}
		if strings.ContainsRune(r.sem().DeclareOptionsWithoutEffect, c) {
			f.inert = true
			// The dialect spells the letter and this engine models
			// nothing it does, so it is taken in silence and decides
			// nothing — see Semantics.DeclareOptionsWithoutEffect for
			// which lie that is and why it is the smaller one.
			continue
		}
		switch c {
		case 'i':
			f.integer = true
			if f.remove {
				// The explicit `+i`, which is the only spelling allowed
				// to cancel a forced attribute. See declareFlags.
				f.integerOff = true
			}
		case 'r':
			f.readonly = true
			f.readonlyOff = f.remove
		case 'x':
			f.export = true
		case 'C':
			// The compound-variable attribute — `typeset -C c`, which
			// the one dialect that has it also spells `compound c`.
			// Recorded like `-A` and for the same reason: it changes
			// what a later `c=( … )` and a later `${c.a}` mean.
			f.compoundVar = true
		case 'A':
			// The associative attribute, and unlike `-a` it must be
			// recorded: it changes what a later subscript *means*, the
			// way `-i` changes what a later assignment means.
			f.assoc = true
		case 'l':
			f.lower = true
		case 'u':
			f.upper = true
		case 'c':
			// The third case letter, which one dialect has and does not
			// advertise — its own usage line omits it, and this shell
			// prints that line back byte for byte. See
			// Runner.capitalCase for what it makes of a value.
			f.capital = true
		case 'g':
			// Global rather than local: the assignment reaches the
			// global cell however deep the function stack is.
			//
			// Under a plus it is the opposite, and not a no-op. Measured
			// 2026-10-01: `f(){ typeset +g x; x=2; }` leaves a global x
			// alone in zsh 5.9.2 and in bash 5.3 alike — +g is "local",
			// the default a function's declaration already has. It used
			// to set global here whatever the sign. What it
			// additionally decides under `-m` is in declareMatchingKept.
			//
			// Not measured into anything: `-g +g` on one line, where the
			// two shells part (bash keeps global, zsh's last letter
			// wins). A plus never clears a global set by a minus here.
			if f.remove {
				f.globalOff = true
			} else {
				f.global = true
			}
		case 'T':
			// The tie: the operands are a scalar, an array and an
			// optional separator rather than a list of names. Recorded
			// here and read by biDeclare, which takes its own path for
			// them.
			f.tie = true
			if r.sem().DeclareTypeLetter != DeclareTypeLetterNamesAType {
				break
			}
			// Under the *type* reading the rest of the word is the
			// type's name rather than more letters — `-TPt v` declares
			// `v` of type `Pt` — so this is the second case that stops
			// the walk, exactly as `M` is. Asked of the dialect for the
			// same reason: the other shell that spells the letter reads
			// `typeset -TU S s` as the tie plus the unique attribute,
			// and swallowing the `U` as a type name would take a line
			// that shell runs and read it as another one.
			if rest := a[at+2:]; rest != "" {
				f.typeName, f.typeNamed = rest, true
				break letters
			}
		case 'n':
			// A name *reference*: what the operand carries is the name
			// this one stands for, and every later read, write and
			// `unset` through it lands there. Recorded rather than acted
			// on here, because what the letter does depends on the
			// operand — see declareNameref.
			//
			// Under a plus it is the reference being taken away, which
			// is its own declaration rather than the absence of one —
			// see namerefAttributeRemoved.
			f.nameref, f.namerefOff = !f.remove, f.remove
		case 'I':
			// Inherit: the cell this declaration makes starts from what
			// the enclosing scope's name holds instead of from nothing.
			// Recorded rather than acted on here, because what it means
			// depends on whether a scope is taken at all and on whether
			// the operand carries a value — see declareEmpty.
			//
			// Both signs, which is measured: `+I` asks for the same
			// thing. So the sign is read and discarded here rather than
			// kept the way `-h`'s is.
			f.inherit = true
		case 't':
			// The trace attribute. Recorded and listed and otherwise
			// inert, which is measured rather than a shortcut: on all
			// three shells with the letter the name reads back, expands
			// and assigns exactly as it would without it, and the only
			// reader is the DEBUG trap. So this is the same shape `-U`
			// and `-H` have — a property of the *name* that every later
			// listing consults — and `+t` takes it off again.
			f.traced = true
		case 'U':
			// Keep only the first occurrence of each element. Like
			// `-i` and the case attributes it is a property of the
			// *name* rather than of this assignment, so it is
			// recorded and consulted by every later write.
			f.unique = true
		case 'h':
			if r.sem().DeclareHideInScopeLetter == DeclareHideInScopeLetterTakesAString {
				// The other reading: a string argument this shell
				// records nowhere. It may ride on the letter, and where
				// it does the rest of the word is that string and not
				// more letters — `typeset -hx s q=1` leaves `q`
				// *unexported*, the `x` having been the argument. Same
				// shape the `M` letter's mapping name has, and the same
				// reason this is one of the cases that stop the walk.
				f.hideString = true
				if rest := a[at+2:]; rest != "" {
					f.hideStringNamed = true
					break letters
				}
				break
			}
			// Hide *in scope*: a local declaration of a name with this
			// attribute is an ordinary parameter rather than the special
			// one it is spelled like, and the tie the name is half of
			// goes on without it. Recorded with its sign because `+h`
			// takes off an attribute an outer declaration set, which is
			// the one spelling that changes an answer — see
			// hideinscope.go.
			f.hide, f.hideNamed = !f.remove, true
		case 'P':
			// **Private**: the binding this declaration makes is one the
			// functions the declaring call invokes read straight past.
			// See interp/privatescope.go for the rule and for the frame
			// table it is measured from.
			//
			// One bool and no sign, which is measured rather than an
			// omission: `local +P v=1` makes a private exactly as `-P`
			// does — `${(t)v}` is `scalar-local-hide-special` for both —
			// so there is no spelling that takes the request off. Same
			// shape `-I` has, and the opposite of `h`, whose sign is the
			// whole of what it says.
			f.private = true
		case 'H':
			// Hide the value from listings. The name is declared, holds
			// what it holds and reads back exactly as it would without
			// the letter — only a listing that would have written
			// `=value` writes the bare name instead. Recorded rather
			// than acted on at declaration time, because it is a
			// property of the name that a later listing consults, the
			// same shape `-i` has.
			f.hidden = true
		case 'f':
			f.function = true
			f.functionOff = f.remove
			f.functionPlus = f.functionPlus || f.remove
			f.functionMinus = f.functionMinus || !f.remove
		case 'm':
			// The operands are patterns. Recorded rather than acted on
			// here, because what it does depends on every other letter
			// on the line — see declarematching.go.
			f.matching = true
			f.matchNames = f.remove
		case 'M':
			// A character mapping, whose name may ride on the letter —
			// `-Mtolower` — or arrive as the first operand. Where it
			// rides, the rest of the word is that name and not more
			// letters, which is why this is the one case that stops the
			// walk. See interp/declaremapping.go.
			//
			// Asked of the dialect rather than taken from the letter,
			// because the other shell that spells `M` reads the rest of
			// the word as more letters: `functions -Mt` is a refusal of
			// `-t` there, and swallowing the `t` as a mapping name would
			// have taken a refused line and run it. That reading also
			// takes the letter off this parser's hands entirely, before
			// the declaration is reached at all — see biFunctions.
			if r.sem().DeclareMappingLetter == DeclareMappingLetterRegistersAMathFunction {
				break
			}
			f.mapping = true
			if rest := a[at+2:]; rest != "" {
				f.mappingName, f.mappingNamed = rest, true
				break letters
			}
		case 'E':
			// The float attribute again, under the letter that carries
			// a *format* with it. Guarded against an integer letter
			// already read for the reason `F` is, and the two float
			// letters settle between themselves the same way: the first
			// written wins, so `-EF 3` is the exponent form and `-FE 3`
			// the plain one.
			//
			// A dialect that spells the letter and not as a float
			// format falls through to nothing, which is right: it is
			// whatever else the letter is there — today, nothing this
			// engine models, and DeclareOptions and
			// UnimplementedOptionLetters have settled that between them
			// before the loop reached here.
			if r.declareOptionTakesANumber('E') && !f.integer && !f.float {
				f.float, f.floatExponent = true, true
			}
		case 'F':
			if r.declareOptionTakesANumber('F') {
				// The letter is a float's precision in this dialect
				// rather than bash's function listing, and taking a
				// number is that fact rather than a second one: the
				// function listing takes none anywhere it is spelled.
				// See Semantics.DeclareOptionsTakingANumber.
				//
				// The two attributes cannot both stand and the first
				// letter written wins: `typeset -Fi 3` and `-iF 3` are
				// settled by the word ending at the first of them, and
				// `typeset -i -F 3` — two words, where both letters are
				// really read — by this. There is no guard on the
				// integer letter to match, because applyAttributes lets
				// the float branch speak last and one there would decide
				// nothing; a mutant removing it changed no answer.
				if !f.integer {
					f.float = true
				}
				break
			}
			f.funcNames = true
			f.funcNamesOff = f.remove
			f.functionPlus = f.functionPlus || f.remove
			f.functionMinus = f.functionMinus || !f.remove
		case 'L', 'R', 'Z':
			if !r.declareOptionTakesANumber(byte(c)) {
				// The dialect spells the letter but not as a width, so
				// it is whatever else it is there — today, nothing this
				// engine models, which DeclareOptions and
				// UnimplementedOptionLetters have already settled
				// between them before the loop reached here.
				break
			}
			// What `Z` is and which justification survives a pair of
			// them are both dialect answers — see recordWidthLetter,
			// where the two axes are asked.
			r.recordWidthLetter(f, byte(c))
		case 'p':
			// Print rather than declare. `+p` prints too — measured in
			// both shells that spell the option at all.
			f.print = true
		case 'a':
			// The indexed-array attribute, which is what `-A` is for
			// tables. An array is otherwise dynamic here — `typeset -a
			// arr` followed by `arr[0]=x` worked before the letter was
			// recorded at all — so what the attribute adds is the one
			// thing that cannot be inferred from a store with nothing in
			// it: that the name is an *array* holding nothing rather
			// than a scalar holding nothing. `a[i]=(p q)` is the
			// construct that has to tell those apart, since it splices
			// into the first and is refused on the second (#1330).
			f.array = true
		}
		if attached || !r.numberEndsTheWord(byte(c), a[at+2:], words[1:]) {
			continue
		}
		// The next word is this letter's number, so the word ends here
		// and whatever else was written in it is the letter's argument
		// rather than more options — see numberEndsTheWord.
		//
		// A word that already carried its number attached is not this
		// shape and takes no second one: `typeset -F3 4 x=1.5` is `not
		// an identifier: 4` in that shell, so the `4` stays an operand.
		// A plus word takes its number too. Measured 2026-10-03 on ksh93u+
		// 2012-08-01 and zsh 5.9: `typeset +i 16` is the listing of
		// integer names in both, where `typeset 16` is refused as a name,
		// and `typeset +F 3 v=1.5` sets `v` at 0 (#5667). The comment that
		// stood here said the plus word took nothing and the `3` was a
		// second name, which neither shell does.
		return byte(c), 0, false
	}
	return 0, 0, false
}

// readASignAlone reads a sign written as a word of its own, `-` or `+`, as an
// option word, and reports whether the dialect reads it as one at all. Where
// it does not, nothing on f has changed. See parseDeclareFlags.
func (r *Runner) readASignAlone(a string, f *declareFlags) bool {
	if !r.ask(r.sem().SignAloneIsAnOptionWord, "a bare sign as an option word") {
		return false
	}
	// A number a letter was still waiting for is not cleared here,
	// because the scan is about to end and nothing reads it again.
	// It is not silently dropped either: measured, `typeset -F - 3
	// x=1.5` is `not an identifier: 3` in zsh 5.9.2 and here, so the
	// word after the sign is an operand rather than the precision
	// `-F` was waiting for — which is the same thing "the options
	// end" says everywhere else on this builtin.
	//
	// A sign *word* does not change the sign of a letter already
	// written, which is measured in the two columns that read one as
	// an option word at all: `typeset -a + q` is `array-local` in
	// zsh 5.9.2 and `typeset -x v=1; typeset + v` leaves `typeset -x
	// v=1` on ksh93u+, where this engine dropped the letter and
	// answered `scalar-local` and `scalar` (#4836). bash is the
	// third column and never arrives — a bare `+` is a *name* there,
	// and `` `+': not a valid identifier `` — which is what
	// Semantics.SignAloneIsAnOptionWord above has just asked.
	//
	// Still set where no letter was written, because that is the
	// listing the word is: a bare `typeset +` writes names without
	// values, and `f.remove` is what the listing reads.
	if a == "-" || f.letters == "" {
		f.remove = a == "+"
	}
	// And that it was a sign *alone*, which `f.remove` cannot say:
	// `+h` sets that too and means something else entirely. One word
	// reads it — see Runner.refusePrivateDeclaration, where `private
	// + path` is taken and `private +h path` is refused.
	f.plusAlone = a == "+"
	f.minusAlone = a == "-"
	if f.function {
		// And it reaches the function listing where the `f` letter
		// has already been read, which is the same sign meaning the
		// same thing one word later: measured 2026-09-18,
		// `f(){ :; }; typeset -f +` writes `f()` on ksh93u+ and `f`
		// on zsh 5.9.2 — the name alone in both — where
		// `typeset -f -` writes the body. This shell read the sign
		// off the letter alone, so `typeset +f` named the function
		// and `typeset -f +` wrote it out (#3371).
		//
		// The last sign written wins, which is what the two spellings
		// being one question means.
		f.functionOff = f.remove
	}
	return true
}

// refuseTheReferenceLetterInCompany refuses a declaration that wrote the `n`
// letter beside another one, where the dialect will not read the pair at all.
//
// See Semantics.NamerefLetterStandsAlone for the panel. The complaint is the
// **bare** usage block: none of the sentence an option the builtin does not
// have gets in front of it, which is the control that says the refusal is
// about the combination rather than about a letter. The status is the one a
// bad option leaves, and it travels the same road out of the parse — so it
// ends the script exactly where a bad option does, which is what the dialect
// that answers Yes measures.
//
// Asked only where an `n` letter really stood beside another, so a dialect
// with no reference at all is never asked. The sign is not read: `+n -i` is
// refused there as squarely as `-ni`, which is what says the parser is
// looking at the letters and not at what they would have done.
func (r *Runner) refuseTheReferenceLetterInCompany(name string, f declareFlags) int {
	if !f.nameref && !f.namerefOff {
		return 0
	}
	if strings.IndexFunc(f.letters, func(c rune) bool { return c != 'n' }) < 0 {
		return 0
	}
	if !r.ask(r.sem().NamerefLetterStandsAlone, "the reference letter refusing company") {
		if r.unspecified {
			return r.status
		}
		return 0
	}
	r.builtinUsageLine(name)
	return orDefault(r.diag().BuiltinBadOptionStatus, 2)
}

// refuseAFunctionLineLetter refuses a letter this shell has on a variable
// line and has not got on a function one, and answers 0 for every other line.
//
// It is here rather than in the letter loop's refuseOption because the letter
// is *known*: the parser took it and gave it its other meaning, so nothing
// downstream would ever ask whether it was missing. And it is here rather
// than in declareNames — where it was first written — because the *fatality*
// hangs off this function's status: Semantics.TypesetBadOptionFatal is asked
// only of a non-zero code from the option parse, so a refusal raised further
// in would report the same sentence and let the script carry on, where the
// sibling letter beside it in Diagnostics.UnimplementedOptionLetters stops it.
// One refusal, two exits, is exactly the drift this repository keeps finding.
//
// **The table is what says the letter is missing**, and the bare word is
// refused with the named one. It used to require operands, on the reading
// that ksh93's `typeset -fu` with no names is the *listing* of the functions
// the letter marks — which is true and is not this table's business: `u` is
// not in ksh93's row here, precisely because the letter is built. A letter
// that really is missing has no listing to write either, so requiring an
// operand left the bare form falling through to the whole function table —
// `typeset -ft` writing every body in the shell where the letter asks for the
// traced ones (#3101).
func (r *Runner) refuseAFunctionLineLetter(name string, f declareFlags, rest []string) int {
	if code := r.refuseAVariableOnlyLetter(name, f, rest); code != 0 {
		return code
	}
	if !f.function || f.functionOff {
		return 0
	}
	c, missing := f.letterMissingOnAFunctionLine(
		r.diag().UnimplementedOptionLettersOnAFunctionLine[name],
	)
	if !missing {
		return 0
	}
	// The sentence is UnimplementedOptionLetters' own, said in the one place
	// that says it, so the two lists cannot come to word the same fact
	// differently.
	r.complainAboutOption(name, "%s: -%c is not implemented yet\n",
		r.builtinComplaintName(name), c)
	return orDefault(r.diag().BuiltinBadOptionStatus, 2)
}

// refuseAVariableOnlyLetter refuses a letter that makes a *kind of variable*
// on a line that names functions — see
// Diagnostics.VariableOnlyLettersOnAFunctionLine for the measurement.
//
// Which letter is named when the line wrote more than one is the table's
// order and not the line's — see refuseAVariableOnlyLetterByRank. Operands are required, and a `-p`
// makes the line a listing again, which is measured — `declare -f -a` alone
// and `declare -f -p -a f` are both 0.
func (r *Runner) refuseAVariableOnlyLetter(name string, f declareFlags, rest []string) int {
	// The letter is asked about ahead of the `=` an operand carries, which
	// is measured: on bash 5.3.20 `typeset -fi a=1` is `-i: invalid option`
	// and `typeset -fl a=1`, whose letter a function can carry, is the
	// sentence about making functions.
	if code := r.refuseAVariableOnlyLetterByRank(name, f, rest); code != 0 {
		return code
	}
	if w := r.diag().DeclareMakesNoFunction; w != "" && (f.function || f.funcNames) &&
		!f.functionOff && !f.funcNamesOff && !f.print {
		for _, operand := range rest {
			if strings.Contains(operand, "=") {
				r.complainAboutOption(name, "%s\n", Wording(w, "", r.builtinComplaintName(name)))
				return 1
			}
		}
	}
	return 0
}

// refuseAVariableOnlyLetterByRank names the variable-only letter the line
// wrote under a minus, picking by the table's own order rather than by the
// order the line wrote them in. See
// Diagnostics.VariableOnlyLettersOnAFunctionLine.
func (r *Runner) refuseAVariableOnlyLetterByRank(name string, f declareFlags, rest []string) int {
	refused := r.diag().VariableOnlyLettersOnAFunctionLine[name]
	if refused == "" || (!f.function && !f.funcNames) || f.functionOff || f.funcNamesOff ||
		f.print || len(rest) == 0 {
		return 0
	}
	for _, c := range refused {
		for i, w := range f.letters {
			if w == c && i < len(f.letterSigns) && f.letterSigns[i] != '+' {
				r.complainAboutOption(name, "%s: -%c: invalid option\n", r.builtinComplaintName(name), c)
				return 1
			}
		}
	}
	return 0
}

// rankTheNumericLetters settles a declaration that wrote more than one of the
// three numeric type letters, where the dialect ranks them rather than taking
// the first one written.
//
// Measured 2026-09-14 on ksh93u+ 2012-08-01, each read back with `typeset -p`:
//
//	typeset -iF 3 a=1.5     typeset -F 3 a=1.500
//	typeset -Fi 3 a=1.5     typeset -F 3 a=1.500
//	typeset -i -F 3 a=1.5   typeset -F 3 a=1.500
//	typeset -F -i a=1.5     typeset -F a=1.5000000000
//	typeset -EF 3 a=1.5     typeset -E 3 a=1.5
//	typeset -FE 3 a=1.5     typeset -E 3 a=1.5
//
// So the rank is `E` over `F` over `i`, whichever order they stand in and
// whether they share a word or not — where zsh takes the first letter written
// and answers the pairs four different ways. See
// Semantics.NumericTypeLetterPrecedence.
//
// `-iE` is not one of these and never reaches here: that pair is refused
// outright in the column that ranks, which is
// NumericTypeLettersAreExclusive's question and is asked later.
//
// Read off the letters as written for the reason numericTypeLetterCompany is:
// the loop above has already discarded a loser by *order*, so the flags can no
// longer say what the line held. And gated on more than one of them being
// written, so a declaration with a single numeric letter meets no question at
// all.
func (r *Runner) rankTheNumericLetters(f *declareFlags) {
	if numericLetterCount(f.letters) < 2 {
		return
	}
	if r.sem().NumericTypeLetterPrecedence != NumericLetterFloatOutranksTheInteger {
		return
	}
	switch {
	case strings.ContainsRune(f.letters, 'E') && r.declareOptionTakesANumber('E'):
		f.float, f.floatExponent = true, true
	case strings.ContainsRune(f.letters, 'F') && r.declareOptionTakesANumber('F'):
		f.float, f.floatExponent = true, false
	default:
		return
	}
	if f.integer {
		f.integer = false
		// The number goes with the attribute. Whichever numeric letter the
		// word's *last* one was, it read the following digits as its own —
		// `typeset -Fi 3 a=1.5` is the `i` taking a base and `typeset -iF 16
		// a=255` is the `F` taking a precision — and the rank then hands the
		// name to the float letter. Measured on ksh93u+ 2012-08-01: the
		// first lists `typeset -F 3 a=1.500` and the second `typeset -F 16
		// a=255.0000000000000000`, so the number the losing letter read is
		// the winner's, at whatever it means there.
		if f.baseNamed && !f.precisionNamed {
			f.precision, f.precisionNamed = f.base, true
		}
		f.base, f.baseNamed, f.refusedBase = 0, false, ""
	}
}

// numericLetterCount is how many of the three a declaration's letters hold.
func numericLetterCount(letters string) int {
	n := 0
	for _, c := range "EFi" {
		if strings.ContainsRune(letters, c) {
			n++
		}
	}
	return n
}

// aLetterUnderBothSigns settles a letter written under both signs on one
// line, in the dialect where any plus takes it off: every occurrence becomes a
// plus, so each reader of the letter's own sign sees the removal. Where the
// last sign wins instead, nothing needs rewriting. See
// Semantics.ALetterUnderBothSignsComesOff.
//
// And the two container letters, whose fields are read in many places as
// "written", are dropped from the additions where their own sign is a plus on
// a line that otherwise adds: `declare +a -x s=Bc` declares no array in bash
// 5.3.20 or zsh 5.9. Their removal is read off the letters anyway (see
// arrayAttributeRemoved).
func (r *Runner) aLetterUnderBothSigns(f *declareFlags) {
	if !strings.Contains(f.letterSigns, "+") || !strings.Contains(f.letterSigns, "-") {
		return
	}
	asked, anyPlus := false, false
	signs := []byte(f.letterSigns)
	for i := 0; i < len(f.letters) && i < len(signs); i++ {
		c := f.letters[i]
		minus, plus := false, false
		for j := 0; j < len(f.letters) && j < len(signs); j++ {
			if f.letters[j] == c {
				minus = minus || f.letterSigns[j] == '-'
				plus = plus || f.letterSigns[j] == '+'
			}
		}
		if !minus || !plus {
			continue
		}
		if !asked {
			asked = true
			anyPlus = r.ask(r.sem().ALetterUnderBothSignsComesOff,
				"a letter written under both signs on one declaration coming off")
		}
		if anyPlus {
			signs[i] = '+'
		}
	}
	f.letterSigns = string(signs)
	if plus, written := f.lastSign('r'); written {
		f.readonlyOff = plus
	}
	if f.array && f.letterOff('a') && !f.remove {
		f.array = false
	}
	if f.assoc && f.letterOff('A') && !f.remove {
		f.assoc = false
	}
}

// minusWordsUnderALeadingPlus is the mirror of blockALaterPlus: where the
// first option word carries a plus, one dialect reads every later minus word
// as a plus word too, so each letter on the line is a removal. Rewritten
// before the words are parsed, so the line is then exactly the all-plus line
// it reads as, and the rules for one (the value through the standing case
// letter, the reset) apply unchanged. See
// Semantics.EarlierPlusMakesALaterLetterARemoval.
//
// The scan stops where the options do: at `--`, or at the first word that is
// neither an option word nor the number a letter takes (`+i 16`).
func (r *Runner) minusWordsUnderALeadingPlus(args []string) []string {
	if len(args) == 0 || len(args[0]) < 2 || args[0][0] != '+' {
		return args
	}
	var later []int
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if len(a) < 2 || (a[0] != '-' && a[0] != '+') {
			if isAllDigits(a) {
				continue
			}
			break
		}
		if a[0] == '-' {
			later = append(later, i)
		}
	}
	if len(later) == 0 {
		return args
	}
	if !r.ask(r.sem().EarlierPlusMakesALaterLetterARemoval,
		"a minus word after a plus word taking its letters off") {
		return args
	}
	out := append([]string(nil), args...)
	for _, i := range later {
		out[i] = "+" + out[i][1:]
	}
	return out
}

// blockALaterPlus is one dialect's reading of a declaration that writes both
// signs: a plus word that follows a minus word takes nothing off.
//
// `typeset -x e=1; typeset +x e` unexports in every shell that has the
// letters, and `typeset -i +x e` leaves `e` exported in ksh93 — the `-i` has
// made the line a declaration, and the plus word rides along as part of it.
// Order is the whole of it: `typeset +x -i e` *does* unexport there, so this
// is a minus **before** a plus and not simply both being present.
//
// See Semantics.EarlierDeclarationLetterBlocksALaterPlus, which is where the
// panel is and why the field names an order.
func (r *Runner) blockALaterPlus(f *declareFlags) {
	// By word and not by letter, so the function letter counts: `typeset -f
	// +f pa` writes the body there, the `+f` being another `-f` (#5674).
	minus := strings.IndexByte(f.wordSigns, '-')
	if minus < 0 || strings.LastIndexByte(f.wordSigns, '+') < minus {
		return
	}
	if !r.ask(r.sem().EarlierDeclarationLetterBlocksALaterPlus,
		"a plus word after a minus word taking nothing off") {
		return
	}
	f.remove, f.integerOff, f.readonlyOff, f.functionOff = false, false, false, false
	f.hide, f.matchNames = f.hideNamed, false
	f.letterSigns = strings.ReplaceAll(f.letterSigns, "+", "-")
	f.plusBlocked = true
}

// numberEndsTheWord reports whether a letter just read is about to take the
// next word as its number, and so is the last letter its own word can carry.
//
// A number-taking letter does *not* end its word on its own: measured
// 2026-09-07 in zsh 5.9.2, `typeset -ix n=255` exports and `typeset -ir n=255`
// freezes, so the letters behind it are ordinary options when no number
// follows. What discards them is a number actually being taken — `typeset -ix
// 16 n=255` leaves `n` unexported and based 16, `typeset -Fx 3 v=1.5` leaves
// `v` unexported at three places, and `-iH n=5` keeps the hiding that `-iH 5
// n` would lose. So the lookahead is the whole rule: a following word of
// digits is what turns the rest of this word into the letter's own argument.
//
// That is also what keeps the dialect from being asked where a script asked
// nothing. Semantics.IntegerAttributeTakesABase refuses when it has not been
// answered, and a plain `typeset -i n` or `typeset -irx v=1` must meet no
// question at all — neither has a number in it to have a question about.
//
// An attached number with more of the word behind it — `-F3g`, `-i16x` — is
// attachedNumberBeforeMoreLetters', read before this is reached (#5685).
func (r *Runner) numberEndsTheWord(c byte, rest string, later []string) bool {
	if !declareOptionMayTakeANumber(c, r.sem().DeclareOptionsTakingANumber) {
		return false
	}
	if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
		return false
	}
	if len(later) == 0 || !isAllDigits(later[0]) {
		return false
	}
	if !r.declareOptionTakesANumber(c) {
		return false
	}
	if rest == "" {
		// The letter ends its word, which every dialect with a
		// number-taking letter reads as taking the number.
		return true
	}
	// A letter with more word behind it. One dialect takes the number here
	// and discards the rest of the word; the other leaves the number an
	// operand. Asked last, so a dialect whose letter takes no number at all
	// — and a word with no following digits — never meets the question.
	return !r.ask(r.sem().DeclareNumberDetachedOnlyAtTheWordEnd,
		"a detached number reaching a letter that does not end its option word")
}

func biDeclare(r *Runner, _ context.Context, args []string) int {
	// A line of plain names over nothing, where this word makes locals, needs
	// none of the setup below: see plainline.go. What it does not take is the
	// rest of the line.
	if plainLineWords(args) && r.plainLineRunner() && r.plainTypesetLine(declareFlags{}) {
		rest, status, done := r.typesetPlainLine(args, declareFlags{})
		if done {
			return status
		}
		args = rest
	}
	defer func() { r.listsOneElementPerLine = false }()
	// A function without the `function` word declares into the keyword call
	// it runs in, where the dialect gives only such a call a scope (#6488).
	defer r.declareInTheKeywordCallersScope()()
	name := r.inBuiltin
	if name == "" {
		name = "declare"
	}
	known := r.sem().DeclareOptions
	if known == "" {
		known = declareOptionLetters
	}
	written := args
	args, f, code := r.parseDeclareFlags(name, args, known)
	if code != 0 {
		// A bad option ends the script where the dialect counts `typeset`
		// among its special builtins — ksh93, where any of the builtin's
		// failures is fatal, so the honest refusal of a letter it has and
		// this shell does not stops the script the same way.
		if r.ask(r.sem().TypesetBadOptionFatal, "a bad `typeset` option ending the script") {
			r.status = code
			r.fatalUsageQuiet()
			return code
		}
		r.refusedLineDeclaresItsLiterals(written, known, name != "export" && name != "readonly")
		return code
	}
	return r.declareNames(name, args, f)
}

// exportContainerLetterForThisOperand takes the container letter back off where
// the word was `export` and this operand carries no value.
//
// Per operand, because that is what was measured: `export -A a b=1` records a
// table for `b` and nothing for `a`. See
// Semantics.ExportContainerLetterNeedsAValue for the rows, and note that it is
// asked only where one of the two letters was really written — a plain
// `export A=1` raises no question, and no dialect without the letters can reach
// one.
func (r *Runner) exportContainerLetterForThisOperand(name string, f declareFlags, hasValue bool) declareFlags {
	// literalOperands beside hasValue, for the reason compoundKindChanged reads
	// it that way: an *array literal* operand reaches this loop as the bare name
	// with the parentheses held aside, so the string alone would say the operand
	// carried nothing — and `export -A m=([k]=v)` is a table in the reference.
	if hasValue || r.literalOperands[name] || !f.exportForced || (!f.array && !f.assoc) {
		return f
	}
	if !r.ask(r.sem().ExportContainerLetterNeedsAValue,
		"the container letter on a valueless `export` operand recording nothing") {
		return f
	}
	f.array, f.assoc = false, false
	return f
}

// declareNames is the declaration itself, once the letters have been read.
//
// Its own function because `integer` is the same declaration under a second
// name with the integer attribute already decided, and a second copy of this
// is the thing that would drift. See integerbuiltin.go.
//
//nolint:funlen,gocognit,nestif // complexity outlier: refactor in #7907
func (r *Runner) declareNames(name string, args []string, f declareFlags) (endStatus int) {
	defer func() {
		if st, ok := r.restrictedRefusalStatus(args, f, false); ok {
			endStatus = st
		}
	}()
	// The hide attribute a name was already carrying does not survive this
	// line changing the name's kind — see kindChangeForgetsTheHide, and
	// watchDeclarationKinds for which names a line can retype and why a line
	// writing the letter is exempt. Deferred so that the two dozen refusals
	// below, each of which leaves the kind where it was, do not have to say
	// so one at a time.
	r.noteTheHideLetter(f)
	args, moved := r.namespaceDeclarationOperands(args, f)
	if moved != nil {
		outer := r.namespaceMovedOperands
		r.namespaceMovedOperands = moved
		defer func() { r.namespaceMovedOperands = outer }()
	}
	if w, on := r.watchDeclarationKinds(args, f); on {
		defer r.endHiddenWatch(w)
	}
	if f.function || f.funcNames {
		// A marking letter written under a plus, in the one shell that
		// refuses it. Ahead of everything because it is a refusal of the
		// *line* rather than of anything it went on to ask for: measured
		// 2026-09-12 on zsh 5.9.2, `functions +u`, `typeset +fu` and
		// `typeset +fu 'p*'` are all `invalid option(s)` at 1, with and
		// without operands alike. See Diagnostics.MarkingLettersUnderPlus
		// for why the refused set is written out rather than derived from
		// the letters that mark.
		if refusal := r.diag().MarkingUnderPlusRefusal; refusal != "" {
			if _, under := f.markingLetterUnderPlus(r.diag().MarkingLettersUnderPlus); under {
				r.diagf("%s: %s\n", r.builtinComplaintName(name), refusal)
				return 1
			}
		}
	}
	if f.mapping {
		switch r.sem().DeclareMappingLetter {
		case DeclareMappingLetterNamesACharacterMapping:
			return r.declareMapping(name, args, f)
		case DeclareMappingLetterUnspecified:
			r.errf("%s\n", r.diag().Report(r.name(), r.line,
				r.unanswered("the `M` letter of a declaration")))
			r.status, r.unspecified = 2, true
			return r.status
		}
	}
	if f.hideString && !f.hideStringNamed {
		// The string arrives as the next word where it did not ride on the
		// letter, and a letter with nothing behind it at all is refused with
		// this shell's own sentence and its usage block. Ahead of every
		// reading below because the word is consumed either way: a line read
		// without taking it would declare a name that shell never saw.
		if len(args) == 0 {
			r.diagf("%s\n", Wording(r.diag().DeclareHideStringMissing,
				"%[1]s: -h: string argument expected", r.builtinComplaintName(name)))
			return r.refuseWithUsage(name)
		}
		args = args[1:]
	}
	if f.matching {
		switch r.sem().DeclareMatchingLetter {
		case DeclareMatchingLetterMoves:
			// The letter *moves* a parameter here, and the operands are
			// `new=old` rather than patterns — a different command with the
			// same spelling. Ahead of the empty-operand branch below because
			// this reading has nothing to fall back to: measured, a bare
			// `typeset -m` writes nothing at all where the pattern reading's
			// bare form writes the whole table. See interp/declaremove.go.
			return r.declareMove(name, args, f)
		case DeclareMatchingLetterUnspecified:
			// A dialect that spells the letter and has not said which of the
			// two it means. Refused by name rather than given one shell's
			// reading, the way every unanswered axis is: the two share no
			// operand grammar, so a guess would read a script's patterns as
			// renames or the other way about.
			r.errf("%s\n", r.diag().Report(r.name(), r.line,
				r.unanswered("the `m` letter of a declaration")))
			r.status, r.unspecified = 2, true
			return r.status
		}
		if len(args) == 0 {
			// `-m` with nothing to match is *ignored*, which is measured
			// rather than assumed: `typeset -m` writes the whole parameter
			// table exactly as the bare word does, and `typeset +m` writes
			// it too. So the letter is dropped here and whatever else was
			// written decides, which is how a bare `typeset +m` reaches the
			// bare listing rather than a filtered one.
			f.matching, f.matchNames = false, false
			if withoutMatching(f) == (declareFlags{}) {
				return r.bareDeclarationListing()
			}
		} else {
			return r.declareMatching(name, args, f)
		}
	}
	if (f.function || f.funcNames) && len(args) > 0 {
		// The *trace* mark, which is a record on a name that already exists
		// rather than a stub for one that does not, and which takes the
		// whole line: `functions -t f` writes no listing, and so does
		// `typeset -ft f`.
		//
		// Ahead of the marking branch below and returning, which is
		// measured rather than a simplification: `functions -tu f` over a
		// *defined* `f` leaves `functions -u` empty and `functions -t`
		// holding it, so the autoload half of that line records nothing for
		// this branch to be stealing.
		//
		// The status is its own — `functions -t f nosuch` is 1 for the name
		// that is not a function. See interp/functiontrace.go.
		if written, removed := r.traceLettersWritten(f); written != "" || removed != "" {
			return r.setFunctionTraceMarks(args, written, removed)
		}
	}
	if f.function && len(args) > 0 && r.markingLetters(f.letters) {
		// Not a listing at all: this line *makes* the names functions whose
		// bodies are read the first time they are called. See
		// Runner.SetFunctionMarkedUndefined for the seam and
		// Semantics.FunctionLettersThatMarkUndefined for which letters say
		// so.
		//
		// Ahead of the listing branch because it is the same letters read
		// the other way: `typeset -fu nm` writes nothing and leaves `nm`
		// waiting, where this engine answered with a silent listing of a
		// function that did not exist (#1753).
		//
		// Both signs come here and the hook is told which, because the two
		// are the same record written and unwritten: `typeset +ft f` takes
		// the tracing mark off in ksh93u+, measured, where `typeset +fu nm`
		// is `invalid option(s)` in zsh. The refusing dialect never reaches
		// this line — Diagnostics.MarkingUnderPlusRefusal is raised at the
		// top of this function — so routing the plus form here costs it
		// nothing and gives the shell that has one somewhere to put it.
		return r.markUndefinedFunctions(r, args, f.letters, f.remove)
	}
	if f.function || f.funcNames {
		// The function table rather than the variables, and the *sign* of
		// the `f` letter picks the shape: `-f` writes the functions
		// themselves and `+f` writes only their names. `-F` is a third
		// spelling of the second, in the one dialect where that letter is
		// not a float's precision. `-p` alongside changes nothing — the
		// flags already mean print, and `typeset +fp` is the name (#1576).
		//
		// The same reading declareMatching already makes of the same field:
		// `typeset +fm '_*'` names its matches and `typeset -fm '_*'` writes
		// their bodies. Asking `f.funcNames` alone here is what left the
		// plus form printing bodies while the pattern form printed names.
		if code, done := r.functionLineUnderBothSigns(args, &f); done {
			return code
		}
		namesOnly := f.funcNames && !f.funcNamesOff
		if f.functionOff || f.funcNamesOff {
			if !r.ask(r.sem().FunctionNamesUnderPlus, "`typeset +f` naming its functions") {
				if r.unspecified {
					return r.status
				}
				// The sign is not a request for names here: it takes the
				// function attribute *off*, and a name that is no longer a
				// function is nothing this builtin has to say. What is left
				// is the bare word, whose listing is a different command
				// entirely.
				//
				// Measured 2026-09-12 on bash 5.3.15: `declare +f` with no
				// operands is byte-identical to `declare` — `diff <(declare
				// +f) <(declare)` is empty — and `declare +F` is the same
				// line again. With operands it is a silent 0 that leaves the
				// function defined, which `declare -F` afterwards shows. So
				// the letter reaches the listing rather than writing one of
				// its own (#1754).
				if len(args) == 0 {
					return r.bareDeclarationListing()
				}
				return 0
			}
			if r.unspecified {
				return r.status
			}
			namesOnly = true
		}
		if r.unspecified {
			return r.status
		}
		narrowed := false
		if len(args) == 0 {
			// A listing carrying a marking letter and no operands is not the
			// whole table: it is the functions holding that mark, which is
			// the same set a bare `autoload` writes out in the shell with
			// the notion. See Runner.SetMarkedFunctions for the measurements
			// and for why the letters are a union.
			//
			// Only with no operands. With them the letters are attributes
			// being *set* on the names rather than a filter over them —
			// measured, `functions -U g` gives the ordinary function `g` the
			// U mark, and `typeset -f +U f2` takes it off `f2` and writes
			// nothing whatever `f2` holds. The minus half of that is the
			// marking branch above; the plus half is not modeled here.
			// And the same rule for the letters that are *attributes* of a
			// function rather than marks on one: with no operands they are
			// a filter over the table and a union, so `declare -Frx` is the
			// functions holding either. See
			// Semantics.FunctionAttributeLetters, and the operand form just
			// below, which sets instead.
			// A plus letter filters too where the function letter itself was
			// under a plus: `typeset +fx` is the marked functions' names in
			// ksh93 as `-fx` is their bodies (#5674). Not beside a minus one:
			// `declare -F +x` lists every function in bash 5.3.20.
			attrs := r.functionAttributeLettersWritten(f)
			if f.functionOff {
				attrs += r.functionAttributeLettersRemoved(f)
			}
			if attrs != "" {
				args, narrowed = r.functionsHoldingAttributes(attrs), true
			} else if minus, _ := r.functionLineNamesNoFunction(name, f); minus {
				// A letter no function can hold: the population is empty
				// and nothing is
				// written. Measured 2026-09-16 on bash 5.3.20, `declare -f
				// -a` and `declare -F -i` are each silent at 0 with functions
				// defined, where `declare -F +i` is the whole listing.
				args, narrowed = nil, true
			}
			// And the trace letters, which narrow the same way and are a
			// union with each other: measured, with `f` marked `-T` alone,
			// `functions -t` writes nothing, `functions -T` writes the body
			// and `functions -tT` writes it too.
			//
			// The **sign** is deliberately not read here, though `functions
			// +t` really does name its functions where `functions -t`
			// writes them out. It is already names-only by the time this
			// runs — the plus on the option word is the same plus that
			// makes a bare `functions +` a list of names — and a second
			// `namesOnly = true` here passed every case while deciding
			// nothing. A mutation that deleted it killed no test, which is
			// how it was found.
			if written, removed := r.traceLettersWritten(f); written != "" || removed != "" {
				args, narrowed = r.functionsHoldingATraceMark(written+removed), true
			}
			if marked, narrow, plus := r.markedFunctionListing(f); narrow {
				args, narrowed = marked, true
				if plus {
					// A marking letter under a plus names its functions
					// where a minus writes them out, and it does so however
					// the `f` letter was signed: `typeset -f +U` is the name
					// alone and `functions +U -u` names them too, so neither
					// the `f` letter's sign nor the last option word's
					// answers this.
					namesOnly = true
				}
			}
		}
		// With operands the same letters *set* the attribute rather than
		// choosing a population: measured 2026-09-16 on bash 5.3.20,
		// `declare -fr b`, `declare -Fr b`, `declare -rf b` and `typeset -fr
		// b` all freeze `b` and write nothing, where without a letter the
		// same line is a listing. Behind the narrowing above, which only
		// happens with no operands, so the two readings cannot both fire.
		if !narrowed && len(args) > 0 {
			attrs, removed := r.functionAttributeLettersWritten(f), r.functionAttributeLettersRemoved(f)
			if attrs != "" || removed != "" {
				return r.setFunctionAttributes(name, args, attrs, removed)
			}
			if _, written := r.functionLineNamesNoFunction(name, f); written && !f.print {
				// Only a plus of a letter no function holds is left here —
				// the minus was refused as the options were read — and it
				// takes away what was never there: `declare -f +a f` is a
				// silent 0 in bash 5.3.20, not the listing it would be
				// without the letter.
				return 0
			}
		}
		// `-p` alongside asks for the reissuable shape, so it is also where
		// extended debugging's location does *not* go: measured on bash
		// 5.3.15, `shopt -s extdebug; declare -F g` is `g 1 ./lib2.sh` and
		// `declare -Fp g` is `declare -f g` with no location in it at all.
		return r.declareFunctions(args, narrowed, namesOnly, f.funcNames,
			r.LocatesFunctions() && !f.print, f.print)
	}

	if f.tie {
		switch r.sem().DeclareTypeLetter {
		case DeclareTypeLetterNamesAType:
			// The letter names a *type* here and the operands are type
			// names rather than a scalar and an array — a different command
			// with the same spelling. Ahead of every branch below because
			// this reading has nothing in common with the tie's: a bare
			// `typeset -T` is a listing under both readings and the two
			// list different things, and the operand form shares no
			// grammar at all. See interp/declaretype.go.
			return r.declareType(name, args, f)
		case DeclareTypeLetterUnspecified:
			// A dialect that spells the letter and has not said which of
			// the two it means. Refused by name rather than given one
			// shell's reading, the way every unanswered axis is: a guess
			// would tie two of a script's type names together or declare a
			// scalar and an array as types.
			r.errf("%s\n", r.diag().Report(r.name(), r.line,
				r.unanswered("the `T` letter of a declaration")))
			r.status, r.unspecified = 2, true
			return r.status
		}
	}

	if numericTypeLetterCompany(f) &&
		r.ask(r.sem().NumericTypeLettersAreExclusive, "the integer and float letters on one declaration") {
		// The two numeric type letters cannot both stand here, and the
		// refusal is the builtin's usage block rather than a complaint about
		// either letter — measured, both orders answer the same way. See the
		// axis; the other reading lets the first letter written win, which
		// the parse has already settled by the time this is reached.
		return r.refuseWithUsage(name)
	}
	if widthLetterCompany(f) && r.declareOptionTakesANumber('L') &&
		r.ask(r.sem().WidthLettersExcludeTheIntegerLetter,
			"the integer and width letters on one declaration") {
		// The integer letter and a width letter cannot both stand here, and
		// the refusal is the builtin's usage block rather than a complaint
		// about either letter — measured, every order answers the same way.
		// See the axis; the other reading lets the first letter written win,
		// which the parse has already settled by the time this is reached.
		//
		// Gated on the dialect having the letters as widths at all, so a
		// shell where `L` means something else never meets the question: a
		// bare `strings.ContainsAny` would ask it of a letter this engine
		// read as a width nowhere.
		return r.refuseWithUsage(name)
	}
	if r.unspecified {
		return r.status
	}
	if f.hidden {
		switch r.sem().DeclareHideValueLetter {
		case DeclareHideValueLetterUnspecified:
			// A dialect that spells the `H` letter and has not said which of
			// the two things it is. Refused by name rather than given one
			// shell's reading, the way every unanswered axis is: a guess
			// either withholds a value a script's listing is meant to carry
			// or writes a letter into one that never had it. See
			// interp/declarehide.go.
			r.errf("%s\n", r.diag().Report(r.name(), r.line,
				r.unanswered("the `H` letter of a declaration")))
			r.status, r.unspecified = 2, true
			return r.status
		case DeclareHideValueLetterIsAnInertAttribute:
			if hideValueLetterCompany(f) {
				// The letter and the integer attribute are exclusive under
				// this reading: measured, `typeset -iH n=5` and `integer -H
				// n=5` are both the builtin's usage block at 2 with nothing
				// above it. zsh takes the pair and lists `typeset -i n`, so
				// this belongs to the reading rather than to the letter.
				return r.refuseWithUsage(name)
			}
		}
	}

	if len(args) == 0 && !f.tie {
		f = r.plusLettersSelectNothing(name, f)
		if r.unspecified {
			return r.status
		}
		if code, answered := r.declarationListing(f); answered {
			return code
		}
	}

	// **Not under `-p`**, where the letter is a *filter* on a listing and not
	// a declaration at all. The comment that stood here said `typeset -pT`
	// with names "is not a shape any shell measured has"; it is one, and it is
	// the listing `typeset -p` gives those names — see tieUnderThePrintLetter
	// for the rows. Still behind the bare listing above, because `typeset -T`
	// alone is a listing of its own (#5101).
	//
	// The **plus** form keeps the tie route: `typeset +pT A` is `use unset to
	// remove tied variables` in the reference, the same refusal `typeset +T A`
	// gets, so the sign wins over the print letter and that row was already
	// right.
	if !f.print || (f.remove && len(args) > 0) {
		if code, isTie := r.tieDeclaration(name, args, f, false); isTie {
			return code
		}
	}
	if f.print {
		if strings.HasPrefix(f.letterSigns, "+") {
			// The first option word plus-signed, which one dialect reads as
			// the listing without its values: the key is that word's sign
			// and not the sign on `p`. See
			// Semantics.PlusSignedPrintListsNoValues.
			without := r.ask(r.sem().PlusSignedPrintListsNoValues,
				"a `-p` listing whose first option word is plus-signed")
			if r.unspecified {
				return r.status
			}
			outer := r.listingWithoutValues
			r.listingWithoutValues = without
			defer func() { r.listingWithoutValues = outer }()
		}
		if len(args) == 0 && f.attributeLetterWritten() {
			// `-p` beside an attribute letter and no operand is the
			// *filtered* listing, and the filter is built: it is the one
			// `export -p` already walks this very renderer with. The comment
			// that used to stand here said it was not built, and so this fell
			// through to the whole table — `declare -pi` wrote every variable
			// the shell had, at status 0, where the letter asked for the
			// integer ones.
			//
			// Unanimous across the panel, measured 2026-09-15 over a table
			// holding one integer, one readonly, one export and one plain
			// scalar, each shell counting the rows of its own `typeset -p -i`
			// against its own bare `typeset -i`:
			//
			//	bash 5.3.20   9 filtered   (bare -i: 9)
			//	bash 3.2      8 filtered   (bare -i: 8)
			//	zsh 5.9.2    19 filtered   (bare -i: 30)
			//	ksh93        10 filtered   (bare -i: 10)
			//
			// So it is the core's and not an axis, and all three of our
			// dialects had it: bash wrote 23 rows where the letter asked for
			// 1, zsh 62 and ksh 13.
			//
			// Through declarePrintForm rather than through the bare listing,
			// because `-p` picks the *shape* as well as the set: zsh and
			// ksh93 both write `n1=1` for a bare `typeset -i` and `typeset -i
			// n1=1` for `typeset -p -i`, so routing this to the bare walk
			// would have filtered the rows and then written them in the wrong
			// form in two columns of three.
			//
			// Only with no operand. `declare -pi name` is not a filter in any
			// of them — bash writes `declare -- p1="plain"` at 0 for a name
			// carrying no integer attribute — so the operand form is left to
			// declarePrint below, which already answers it.
			code, _ := r.filteredPrintListing(f)
			return code
		}
		// The operands of this listing are its own to perform first, in the
		// two columns that perform them: `typeset -p s=5` declares and shows
		// in one line, and what it shows is what it has just stored. See
		// interp/declareprintoperand.go, which also holds the listing back
		// until Runner.assignOperands has landed the parenthesized ones.
		if code, took := r.declarePrintPerformsItsOperands(name, args, f); took {
			return code
		}
		// A letter alongside `-p` that no listing filters on decides nothing,
		// and refusing the combination would break the plain use to be honest
		// about the rare one.
		return r.declarePrint(args)
	}

	// The operands are names, and this is where that is finally asked.
	//
	// `export`, `readonly`, `local`, `unset` and `set -A` all go through
	// builtinNames and refuse a bad operand in the dialect's words; this
	// builtin split each operand at `=` and got on with declaring whatever
	// was on the left, so `typeset ':'` created a parameter called `:` and
	// reported success where the shells it copies refuse — two of them
	// fatally. Only the `-T` path asked, which is what made the wordings
	// exist without anything else reading them (#1096).
	//
	// Below `-f`, `-F` and `-p` on purpose: those take function names and
	// listing operands, which are not this rule — measured, `typeset -f 1x`
	// is a silent 1 in every shell that has the word and `typeset -p 1x`
	// gets a complaint about the *listing* rather than about the name.
	//
	// The complaint name rather than the invoked one, because one dialect
	// renames this builtin in its own diagnostics: ksh93's `integer 1x` says
	// `typeset: 1x: invalid variable name`, where zsh's says `integer`. That
	// is Diagnostics.BuiltinComplaintName doing the job it already does for
	// an unknown option.
	// A fatal refusal comes back as `ended` rather than as a control flag,
	// because the operands that *were* names are declared first and the
	// script stops after them — real zsh's `. f` over `typeset ":" ok=1`
	// leaves `ok` at 1, and this left it empty until the give-up was held
	// back (#1211). The flag is raised below the loop.
	// Kept before the loop, whose own `name` is the operand: a per-operand
	// refusal that has to say which word was written cannot reach the
	// parameter any more once the shadowing begins.
	complaintName := r.builtinComplaintName(name)
	// The two letters that carry `export`'s own refusals onto whatever word
	// the line was written with — the export letter and the reference
	// letter, under either sign. One condition, because the two refusals
	// travel together and a line that earns one earns the other.
	if f.export || f.nameref || f.namerefOff {
		// The **reason** a bad name is refused for: measured 2026-09-14 on
		// ksh93u+ 2012-08-01, `typeset -x 3` is `typeset: 3: is not an
		// identifier` where `typeset -r 3`, `typeset -l 3` and a bare
		// `typeset 3` are all `invalid variable name`. The builtin still
		// names *itself* in every one of them, so only the reason moves —
		// which is why this re-keys the wording and does not rename the
		// builtin. See Diagnostics.ExportLetterTakesExportsBadName.
		//
		// The reference letter says the same, under either sign: `typeset -n
		// 1x`, `typeset -n 1x=v` and `typeset +n 1x` are all `is not an
		// identifier` there. It was one row and recorded rather than modeled
		// while the only way to reach it was a name beginning with a digit;
		// the dotted operand below is what gave it three.
		if r.diag().ExportLetterTakesExportsBadName {
			outer := r.badNameWordedAs
			r.badNameWordedAs = "export"
			defer func() { r.badNameWordedAs = outer }()
		}
		// And **which** names are bad: neither letter will take one with a
		// dot in it, where every other letter on this word takes a compound
		// member. The company the letter keeps does not matter either —
		// `-xr` refuses as `-x` does. See Runner.dottedBuiltinName.
		outer := r.dottedOperandRefusedByALetter
		r.dottedOperandRefusedByALetter = true
		defer func() { r.dottedOperandRefusedByALetter = outer }()
		// The reference letter refuses the dotted word whatever it carries,
		// where the export letter lets one with a value reach the store and
		// its missing parent. See Runner.refuseAnOperandWithNoParent.
		outerValued := r.dottedOperandRefusedWithAValue
		r.dottedOperandRefusedWithAValue = f.nameref || f.namerefOff
		defer func() { r.dottedOperandRefusedWithAValue = outerValued }()
	}
	if f.nameref {
		// **An empty name references itself**, which is the one bad name the
		// reference letter words differently. See
		// Runner.emptyNameIsASelfReference.
		outer := r.emptyNameIsASelfReference
		r.emptyNameIsASelfReference = true
		defer func() { r.emptyNameIsASelfReference = outer }()
	}
	args, code, ended := r.builtinNames(complaintName, args, false)
	if r.unspecified {
		// An unanswered axis inside the name check is not a refusal to carry
		// past: nothing was decided, so nothing is declared.
		return code
	}
	status := code

	// The freeze exemption one operand may be granted, put back at the end of
	// the builtin however it returns. Set per operand below rather than here,
	// because two names on one line are two separate questions — `readonly f
	// s; typeset -i f s` retypes both and `readonly f; typeset -i f s` only
	// the one that was frozen. See numericTypeLetterRetypesFrozen.
	outerRetyping := r.retypingFrozen
	defer func() { r.retypingFrozen = outerRetyping }()
	// And the name a refusal through a **reference** speaks of, which is
	// this operand's own where the dialect says so — see
	// Runner.declarationRefusalNamesTheOperand. Restored rather than cleared
	// for the reason above it: a declaration can be written inside one.
	outerSpokenAs := r.refusalSpokenAs
	defer func() { r.refusalSpokenAs = outerSpokenAs }()
	// A `-g` declaration written inside a call that was given an assignment
	// prefix writes the shell's own cell, *underneath* the binding the prefix
	// put on the name — so the temporary bindings come off for the length of
	// the line and go back on after it, with whatever the declaration left
	// underneath them recorded as what the outermost call gives back. See
	// interp/globalunderacallprefix.go.
	//
	// Around the whole line rather than around the store, because every step
	// of the declaration lands on that cell and not the value alone: measured
	// 2026-09-18 on bash 5.3.20, `declare -gx e=3` under a prefix leaves
	// `declare -x e="3"` behind and `declare -gr f=3` leaves `declare -r
	// f="3"`.
	if f.global {
		var held []string
		for _, a := range args {
			name, _, _, _ := r.declarationOperand(a)
			if name == "" {
				continue
			}
			held = append(held, name)
			if r.literalOperands[name] {
				// And the same letter recorded for the operand assignment
				// that runs after this builtin has returned, which is where
				// an array literal is really written — the seam
				// indexedLetterHere exists for, and for the same reason: the
				// parser hands the utility a bare name and the assignment
				// cannot see the letters. See interp/globaloperand.go.
				if r.globalLetterHere == nil {
					r.globalLetterHere = map[string]bool{}
				}
				r.globalLetterHere[name] = true
			}
		}
		// The running command's own prefix first, because it is the
		// innermost of the three stacks a `-g` write goes under: lifting it
		// reveals whatever the *call's* prefix put there, which is what the
		// lift below then has to see. The two undos run in the other order,
		// which is what a pair of defers gives. See
		// interp/globalunderitsownprefix.go.
		defer r.globalDeclarationRunsUnderItsOwnPrefix(held)()
		defer r.globalDeclarationRunsOnTheShellsOwnCell(held)()
	}

	// See biReadonly: a refusal made anywhere in an operand whose parentheses
	// the quoting hid names the builtin, and the claim belongs to the operand
	// being read rather than to the call.
	defer func(was bool) { r.rereadingAQuotedLiteral = was }(r.rereadingAQuotedLiteral)
	defer func(was bool) { r.declarationEvaluatesItsValue = was }(r.declarationEvaluatesItsValue)
	// A fold a case letter holds back from one operand's value. See
	// caseLettersKeptApart.
	defer func(was bool) {
		r.caseFoldMayBeHeld, r.caseFoldHeld = was, ""
	}(r.caseFoldMayBeHeld)
	r.caseFoldMayBeHeld = true
	// A line with no letters that makes locals may take an operand over a
	// name with nothing standing under it without the questions below, as
	// `local` does — see emptyshadow.go.
	var plainScope *scope
	var plainAsked lettersAsked
	if r.plainTypesetLine(f) {
		plainScope, plainAsked = r.scopes[len(r.scopes)-1], askLetters(f)
	}
	for _, a := range args {
		// This line's numeric letter is what evaluates the value, which is
		// the question typedValueFatal asks.
		name, value, hasValue, appends := r.typesetOperandHead(a, f)
		if !hasValue && f.plusBlocked && !r.literalOperands[name] {
			// A line carrying a plus word declares nothing for a valueless
			// operand over a name with no binding: not the letters a minus
			// word wrote, and not a record that the name exists. Measured
			// 2026-10-03 on ksh93u+, `typeset -i +x s; s=1+2` holds `1+2`
			// and `typeset -t +x s; typeset -p s` lists nothing, where both
			// lines land their letters over a name that is there, and with
			// a value (#5667).
			if _, known := r.declarationOf(name); !known {
				continue
			}
		}
		var literal *syntax.Assign
		if len(r.arrayOperands) > 0 {
			// An array literal written earlier on this line, on the name this
			// operand reaches, is stored first; and a bare name is where one
			// was written. See interp/arrayoperandorder.go.
			if hasValue {
				base, _, _ := strings.Cut(name, "[")
				r.storeArrayOperandBefore(base)
			} else {
				literal = r.noteArrayOperandName(name)
			}
		}
		r.rereadingAQuotedLiteral = hasValue && r.operandHidesALiteral(name, value, f, false)
		if plainScope != nil {
			// The line has no letters, or only `-i` (onlyTheIntegerLetter), and the
			// step is the one typesetPlainLine takes: see plainline.go.
			taken, stop := r.typesetOverNothing(plainScope, name, value, hasValue, appends, f, plainAsked)
			if stop {
				return r.status
			}
			if taken {
				continue
			}
		}
		// A **member path** whose base is a reference is a member of the name
		// the reference points at, and the whole operand is about that cell.
		// Here rather than beside attributeFollowsTheReference below, which
		// runs *after* the scope is taken: that rule is keyed on whole names
		// and never saw a dotted one, and redirecting after the shadow would
		// leave the copy standing over `c.b` — a binding nothing reads, with
		// this line's letter recorded on it and given back at the return. See
		// Runner.compoundMemberThroughAReference.
		name = r.compoundMemberThroughAReference(name)
		operandFlags := r.exportContainerLetterForThisOperand(name, f, hasValue)
		if r.kindLetterOverAShellParameterRefused(name, operandFlags) {
			// A kind letter aimed at one of the shell's own parameters, which
			// is refused before anything this operand would do and ends the
			// script. Ahead of the array-literal refusal below because the
			// two are asked of different things — that one is about this
			// line's *value* and this one about the name — and the shell
			// that has both reaches this one first: `typeset -i path=(1 2)`
			// is the special-parameter sentence there. See
			// interp/parameterkindfixed.go.
			return r.status
		}
		if r.fixedSlotRefusesThisOperand(name, operandFlags) {
			// The same rule over a name a call declared **private**, whose
			// slot takes the one kind its declaration gave it — see
			// interp/privatekindfixed.go, where the grid and the ordering
			// against this line's value are.
			return r.status
		}
		if r.typeLetterOverAnArrayLiteralRefused(name, operandFlags) {
			// Ahead of everything else this operand would do, because the
			// shell that refuses declares nothing: the name is not brought
			// into being, no attribute is recorded, and the script stops.
			return r.status
		}
		if r.unspecified {
			return r.status
		}
		// The letters this operand is declared under, which are the line's
		// plus whatever the *name* makes of them: the export letter asks for
		// `-g` too in one dialect, and that is a question about this name's
		// scope rather than about the line. A copy per operand, because the
		// answer differs between two names on one line — `typeset -x a b`
		// where the function has already made `a` local.
		df := operandFlags
		if !df.global && r.exportLetterDeclaresAGlobal(name, df) {
			df.global = true
		}
		if r.unspecified {
			return r.status
		}
		if literal != nil && r.subscriptedLiteralOperandRefused(name, df) {
			// See Runner.subscriptedLiteralOperandRefused (#6828).
			return r.status
		}
		if df.nameref && r.namerefNameCannotBeSubscripted(complaintName, name) {
			// **A reference is a name, and a subscript is not part of one.**
			// Refused per operand and before anything is declared: the
			// operand earns the status and the next one is still declared,
			// which is the shape every other per-operand refusal in this
			// loop takes. See Runner.namerefNameCannotBeSubscripted.
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			r.assignFailed = true
			continue
		}
		if base, subs, subscripted := r.operandSubscripts(r.inBuiltin, name); subscripted &&
			hasValue && r.letterDropsTheSubscript(value, df) {
			// The array letter is on this very line and the value is
			// parenthesized, and there the subscript decides nothing: not
			// where the value goes, not whether it appends, and not whether
			// the value is re-read. The operand is the base name with the
			// text, which is what the branch below this one already does
			// with it. See interp/subscriptedcompound.go.
			name, appends = base, false
		} else if subscripted {
			sub := subs[len(subs)-1]
			if hasValue {
				// A parenthesized value under a subscript is the one shape
				// the re-read excludes, and one column says so before
				// storing the characters. Ahead of the store because it is
				// about the operand as written. See
				// interp/subscriptedcompound.go.
				if !df.global && r.typesetDeclaresALocalHere() && r.producedLocalRefused(base) {
					// `declare FUNCNAME[0]=x` in a function is refused as
					// the whole name is. See ProducedDeclaration.LocalIsRefused.
					continue
				}
				r.warnQuotedCompoundAtASubscript(base, sub, value, appends, df)
				// The operand names an element, so the attributes and the
				// scope are about `a` and the value is about `a[1]`.
				// Splitting at the `=` and handing `a[1]` to the variable
				// store made the whole line a no-op at status 0 — see
				// declareelement.go.
				r.declareElement(base, subs[:len(subs)-1], sub, value, appends, df, true)
				if r.unspecified || r.operandGaveUpTheBuiltin() {
					return r.status
				}
				continue
			}
			// A subscripted operand carrying no value declares the *name*
			// as an array and writes no element in one column, reads the
			// brackets first in another, and writes the element in the
			// third: see valuelessSubscriptedOperand, which owns all three
			// and hands back the name and the letters to declare. Measured
			// 2026-09-12, `typeset a[3]` leaves `declare -a a` in bash and
			// `${#a[@]}` is 0 in bash and ksh93 alike, and an array already
			// standing is left as it is. It used to declare a variable
			// literally named `a[3]` — invisible to `${a[3]}` and to
			// `typeset -p a`, at status 0 (#1380).
			n, letters, done := r.valuelessSubscriptedOperand(base, subs, df, true)
			if done {
				if r.unspecified || r.operandGaveUpTheBuiltin() {
					return r.status
				}
				continue
			}
			if r.unspecified {
				return r.status
			}
			name, df = n, letters
		}
		if r.exportRefusesACompound(name, df) {
			// The export letter over a compound, which one shell will not
			// have at all. Ahead of the shadow and of every attribute
			// because nothing about the operand is to happen: the letter
			// does not land, the value is not stored, and the script ends.
			return r.status
		}
		// Read before the attributes are applied, because `-x` on this very
		// declaration would otherwise answer a question asked about the name
		// it shadows. See shadowedExport.
		wasExported := r.isExported(name)
		if r.restrictedDeclarationRefused(name, df, hasValue, false) {
			// A name restricted mode froze, which a local may not shadow
			// and, in one dialect, no letter may touch. Ahead of the
			// shadow check, which would let the local through. See
			// Runner.restrictedDeclarationRefused.
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			r.assignFailed = true
			continue
		}
		if r.declarationShadowRefused(name) {
			// Reported, and the next operand still declared: bash's
			// `local y=1 x=5 z=2` over a frozen `x` leaves y and z local.
			if r.unspecified || r.ctl == controlExit {
				// Unless the refusal was fatal, where there is no next
				// operand and no status of the builtin's either: falling
				// through to the `return 1` below overwrote the status the
				// fatal error had set, and dash exits 2 for one of those.
				return r.status
			}
			r.assignFailed = true
			continue
		}
		if !df.global && r.typesetDeclaresALocalHere() && r.producedLocalRefused(name) {
			// A parameter the shell keeps for itself, which a local may not
			// stand in front of. See ProducedDeclaration.LocalIsRefused.
			continue
		}
		// Declaring inside a function declares a local, which is unanimous
		// among the three shells that have the name — subject to ksh93's
		// rule about which functions have a scope at all.
		//
		// `-g` is the one thing that changes that: it takes no shadow, so
		// the attributes and the value land on the global cell and `typeset
		// -g x=new` inside a function survives its return even where a
		// `local x` is standing in front of the name.
		//
		// Not taking the shadow is the *whole* of what the letter means, and
		// every other step of the declaration is the same either way.
		// Writing it as an early exit from the loop said otherwise: it made
		// `-g` a second and shorter declaration that dropped every step
		// below the exit. The associative attribute was one of them, and
		// putting `markAssoc` back inside the exit fixed that one letter
		// while leaving the shape that lost it — a valueless `typeset -g n`
		// still brought no name into being, which is the whole of a
		// `typeset -gA a b c` setup line (#989).
		// True until a shadow says otherwise, for the reason shadow's own
		// no-scope case returns it: a declaration that makes no binding —
		// `typeset -g` — is writing over whatever is standing there.
		fresh, redeclared := false, true
		if !df.global {
			r.localOverACycle(name, df, hasValue, value)
			fresh, redeclared = r.shadowTypeset(name)
		}
		if r.kindLetterUntiesAScriptTie(name, df) {
			// A kind letter on one half of a script's tie, landing on the
			// tie's own binding: the pair comes apart and the other half
			// goes, ahead of the attributes below converting this one. A
			// fresh local over an outer tie is not that binding and answers
			// no, while a call's own tie redeclared in the call is. See
			// Runner.kindLetterUntiesAScriptTie.
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			r.assignFailed = true
			continue
		}
		// And a name that is already a **reference** is not what the rest of
		// this operand is about: the attributes, the value and the freeze all
		// belong to what it points at. **After** the shadow, because a shadow
		// this line has just taken has dropped the reference with every other
		// attribute — so a fresh binding is no longer one to follow, which is
		// what leaves `local -i s` over a caller's reference a declaration of
		// the function's own `s`. See interp/namerefattribute.go.
		// The `n` letter under a plus, which is about the **reference** and
		// not about what it points at — so it is answered ahead of the
		// redirect below, which would otherwise carry the rest of the
		// declaration off to the target of a reference this line is removing.
		if df.namerefOff {
			// **A value on this operand goes through the reference before
			// the letter comes off.** `declare -n foo=bar; declare +n -i
			// foo=7+4` leaves `foo` the plain `bar` — the target's name, as
			// the letter's removal always does — and `bar` holding `11`,
			// evaluated under this line's `i`. Measured 2026-09-24 against
			// bash 5.3.20 and bash 5.3.15, which agree; the plain spelling
			// `declare +n foo=zz` writes `zz` into `bar` the same way.
			//
			// This operand's value was dropped on the floor here, because
			// the letter was taken off first and the branch then gave the
			// operand up as finished. The comment below is right that the
			// letter is answered ahead of the redirect — what it missed is
			// that a value **is** carried off to the target, and only the
			// rest of the declaration is not.
			//
			// The through-write is this line's own store rather than a
			// second one: the attributes go on the target first, so `-i`
			// evaluates, which is exactly what the same line without the
			// plus already does.
			if hasValue {
				through := df
				through.nameref, through.namerefOff = false, false
				if target, aimed := r.namerefTarget(name); aimed {
					r.applyAttributes(target, through)
					r.setVarAs(target, value, assignedByDeclaration)
				} else {
					// **Unaimed, and the value is still read as a target.**
					// The plus does not make the operand an ordinary
					// assignment: `declare -n foo; declare +n foo=tgt`
					// leaves `declare -- foo="tgt"` — the reference aimed
					// and then stripped, which is the same two steps the
					// aimed row takes — and `declare +n -i foo=7+4` is
					// `` `7+4': not a valid identifier `` at 1 with no `foo`
					// left at all. Measured the same day, both shells.
					//
					// So the store is made on the name and the aiming rules
					// answer it, exactly as they would without the plus.
					//
					// `name` rather than `target` for what it says, not for
					// what it does: namerefWalk hands back the name itself
					// where there is nothing to point at, so the two spell
					// the same store here. A mutation swapping them changed
					// no row, which is an identity rather than a surviving
					// mutant — the branch is written out because the two
					// cases mean different things, not because they compile
					// differently.
					// The line's other letters land on the name itself where there
					// is no target to carry them to, and the value is read through
					// them: `declare +n -i s=1+2` is `declare -i s="3"` and
					// `declare +n -x s=Bc` is exported, in bash 5.3.20, where this
					// stored the text and dropped the letters (#5673).
					r.applyAttributes(name, through)
					r.setVarAs(name, value, assignedByDeclaration)
				}
				if r.unspecified || r.ctl == controlExit {
					return r.status
				}
				if !r.isNameref(name) {
					// The aim was refused and took the name with it, so
					// there is no letter left to remove and nothing for the
					// rest of this operand to declare. See
					// namerefAssignmentTarget.
					continue
				}
			}
			finished, consumed := r.namerefAttributeRemoved(name)
			if finished {
				continue
			}
			if consumed {
				// The letter has been **spent**: a reference with nothing to
				// point at is gone, and what is left of this operand is the
				// ordinary valueless declaration the comment there describes.
				// Leaving the letter set made `withoutMatching(df)` non-empty
				// below, which is what tells declareEmpty that the line names
				// an attribute and so declares nothing — and the name then
				// had no cell for a listing to print. See
				// Runner.namerefAttributeRemoved.
				df.namerefOff = false
			}
		}
		r.refusalSpokenAs = outerSpokenAs
		if !df.global && r.declarationOverAnOutwardReference(name, value, df, hasValue, appends) {
			// A value that cannot aim the reference, refused before this
			// line's letters land. See
			// Runner.declarationOverAnOutwardReference.
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			r.assignFailed = true
			continue
		}
		if !df.global && r.declarationRefusedOverAChainToASelfReference(name, value, df, hasValue, appends) {
			// The refused value takes the line's letters with it. See
			// interp/selfrefchain.go (#8018).
			if r.ctl == controlExit {
				return r.status
			}
			continue
		}
		if (len(r.scopes) == 0 || df.global) && !df.array && !df.assoc {
			// `declare -x a=(1)` over the cycle: the three warnings, and the
			// array takes the letter. See Runner.literalOperandOverACycle.
			r.literalOperandOverACycle(name)
		}
		if (len(r.scopes) == 0 || df.global) && r.declarationNamesACycle(name, df) {
			// Nowhere to carry a letter to: `declare -x a=1` leaves `a` the
			// reference it was and exports nothing. A value takes the
			// write's own route, which says the pair; without one the
			// operand says it. Not inside a function without `-g`, where the
			// line makes a local of its own. See Runner.declarationOverACycle.
			if hasValue {
				r.setVarAs(name, value, assignedByDeclaration)
			} else {
				r.declarationOverACycle(name, df, true)
			}
			if r.ctl == controlExit {
				return r.status
			}
			continue
		}
		if (len(r.scopes) == 0 || df.global) && (df.array || df.assoc) {
			// A container letter makes the name the container instead, the
			// reference given up with the cycle's warning, and the rest of
			// the operand declares it as it would any plain name. See
			// Runner.arrayWriteOverACycle.
			r.arrayWriteOverACycle(name)
		}
		// Where the attributes and the value part company, which is a
		// reference aimed at an element and nothing else. Read before the
		// redirect below replaces the name, since afterwards the subscript
		// the value belongs to is gone. See Runner.referenceValueTarget.
		valueTarget := r.referenceValueTarget(name, df)
		// Whether this operand is about the name the script wrote or about
		// what a reference points at, kept for the record question below: the
		// global letter does **not** bring a reference's target into being,
		// where every other valueless declaration does. See declareEmpty's
		// leavesAnAttribute argument (#4163).
		followedAReference := false
		if target, follows := r.declarationFollowsTheReference(name, df, hasValue); follows {
			followedAReference = true
			// The refusal the redirect leads to may still be spoken of under
			// the name the script wrote, which is one column's answer and
			// only for a declaration carrying a value. Recorded before the
			// name is replaced, because that is the only place it is still
			// here. See Runner.declarationRefusalNamesTheOperand.
			if hasValue && r.declarationRefusalNamesTheOperand() {
				r.refusalSpokenAs = name
			}
			if r.unspecified {
				return r.status
			}
			name = target
			// Re-read for the redirected name, since the question it answers
			// — what the *shadowed* name carried before this line — is about
			// the cell the attributes are going to land on.
			wasExported = r.isExported(name)
			if !df.global {
				// And the binding is the target's, for the reason
				// aDeclarationThroughAReferenceIsTheTargets gives. Behind
				// the global letter, which is the one spelling that makes no
				// binding at all — `typeset -g v=4` through a reference
				// really does write the shell's own cell, in bash and here
				// alike.
				fresh, redeclared = r.declarationThroughAReferenceShadowsTheTarget(name, fresh, redeclared, r.shadowTypeset)
			}
		}
		// Attributes after the shadow, and ahead of the value: `-i` changes
		// what the assignment on the same line *means*, so it cannot wait
		// until the end the way readonly does — `declare -r c=1` sets c and
		// then freezes it, and applying both up front made the declaration
		// refuse its own value and leave the name empty. What the shadow adds
		// is the other end of the same ordering: it has just taken the outer
		// name's attributes off, so these are the local's own and the caller
		// gets its own back on return. Applied before it, they were saved as
		// the outer name's and outlived the call (#1673).
		if r.numericTypeLetterRetypesFrozen(name, df) {
			// The whole operand is exempt and not only its assignment: a
			// valueless `typeset -gi q` over a frozen scalar re-reads the
			// standing text through applyAttributes and declareEmpty, which
			// reach setVarAs the same way the assignment below does — so a name
			// let past one of them met the refusal at the other and printed the
			// sentence anyway. Put back at the top of the next iteration.
			r.retypingFrozen = name
		} else {
			r.retypingFrozen = outerRetyping
			// And where the dialect does *not* exempt it, a value-shaping
			// letter over a frozen name may be refused before any of the
			// declaration happens. Here rather than at the store, because
			// what the panel refuses is the whole operand: the attribute has
			// to not land either, and a gate inside the store leaves a name
			// carrying a letter the shell being imitated never gave it
			// (#2561). See attributeOverFrozenRefused.
			//
			// Not for a reference letter that does not append, whose freeze is
			// declareNameref's to refuse **behind** the bad target. Measured
			// 2026-12-02 on bash 5.3.20 and ksh93u+, from a script file and
			// under `-c`: `readonly b=1; typeset -n b` is the held bad target
			// `1` in both, as are `declare -n b`, `typeset -gn b` and a held
			// `a b`; `readonly b=1; typeset -n b=1x` and `v=1; declare -rn r=v;
			// declare -n r=1x` are the written bad target in bash; and
			// `readonly b=x; typeset -n b`, `readonly b; typeset -n b`,
			// `typeset -n b=c` and `declare -r A=x; declare -n A` are the
			// freeze (#7486). An append over a frozen reference is refused
			// over the freeze before the join is weighed, so it still comes
			// here.
			if (!df.nameref || appends) && r.attributeOverFrozenRefused(name, df, hasValue) {
				if r.unspecified || r.ctl == controlExit {
					return r.status
				}
				// Reported, and the next operand still declared — the shape
				// every other per-operand refusal in this loop takes.
				r.assignFailed = true
				continue
			}
		}
		if df.array && hasValue && !appends && r.operandIsAPlainWord(name) &&
			r.ask(r.sem().ArrayLetterWithAWordDeclaresAScalar,
				"an array letter declaring a name given a plain word") {
			// The letter declares nothing the word does not: the name is a
			// scalar holding the word. See
			// Semantics.ArrayLetterWithAWordDeclaresAScalar.
			df.array = false
		}
		// What this name carries before the letters land, for the operand
		// to put back if it is refused: a refusal bash reports leaves the
		// name exactly as it found it. Read here rather than at the top of
		// the operand because `name` is the redirected one by now — the cell
		// the attributes are about to reach is the cell that has to go back.
		// See declarationtakenback.go.
		// A fresh local of one of the shell's own slots takes the slot's
		// kind, as `local` does. See Runner.localSlotKind.
		slot := ScalarParameter
		if fresh {
			slot = r.localSlotKind(name, df)
			r.slotLettersSurviveTheShadow(name, df)
			if r.localKeepsTheOuterValue(name) {
				// A name whose local starts as the outer binding, value and
				// attributes — a freeze among them, which then refuses this
				// line's value. See Runner.MarkLocalKeepsTheOuterValue.
				r.restoreTheOuterBinding(name)
				r.restoreTheOuterFreeze(name)
			}
			r.localIntegerLetterOwnsTheBase(name, df)
		}
		if slot == IntegerParameter {
			df.integer, df.base, df.baseNamed = true, r.localSlotBase(name), true
		}
		// What the name carried before the letters land, which only a
		// reference's refused aim puts back — so held only where the line
		// writes the letter, which nothing below turns on (#6373).
		var held declarationHeld
		if df.nameref {
			held = r.holdTheDeclaration(name)
		}
		if hasValue && !appends && !df.global && !df.compoundVar {
			// Before this line's letters land and before the value is
			// stored, so the letters it writes are the ones it keeps and the
			// value is read without the ones it drops. See
			// Runner.declarationAssignmentResets.
			if r.optindKeptThroughThis(name) && df.namesANumericLetter() {
				// A numeric letter on the line replaces the integer one
				// rather than landing beside it: `typeset -Z3 OPTIND=5` is
				// `typeset -Z 3 -R 3 OPTIND=005` there, as over any name.
				r.attrClear(name, attrInteger)
			}
			r.declarationAssignmentResets(name, fresh, df.export, true)
			if r.unspecified {
				return r.status
			}
			if r.plusLetterComesOffAfterTheValue(name, df) {
				// The value goes through the letters the name carries
				// before this line takes any off, so it lands as they would
				// have shaped it: `typeset -l s=A; typeset +l s=B` holds
				// `b`, and `+L` over `-l -L4` keeps the padding.
				value = r.widthPadded(name, r.caseFolded(name, value))
			}
			if r.unspecified {
				return r.status
			}
		}
		// The kind this line names takes the place of the kind the name had,
		// in the one dialect that answers it that way. Ahead of both the
		// numeric attributes below and the container mark further down,
		// because what it clears is what the name was carrying *before* this
		// line's letters land — see interp/kindletterreplaces.go.
		r.kindLetterReplacesWhatTheNameWas(name, df)
		r.noteALetterMakingAFrozenScalarAContainer(name, df)
		// A value a produced parameter this line ends hears before it ends,
		// and is then not stored. Not on a fresh local, whose value is the
		// call's own and no message to the shell's producer. See
		// Runner.producedParameterRetyped.
		var heard *string
		if hasValue && !fresh && !appends && !df.global && !df.compoundVar && !df.nameref {
			heard = &value
		}
		if r.applyAttributesOver(name, df, heard) {
			hasValue = false
		}
		if r.optindCursorMadeHere && name == "OPTIND" {
			r.optindDeclaredAsTheCursor(df, hasValue)
		}
		if hasValue && !fresh && r.compoundNameHolds(name) && r.foldsElements(name) {
			// An attribute **arriving** over a standing array or table reaches
			// the elements already there, in the column that answers
			// CompoundAttribute that way, and it arrives whether or not the
			// same word carries a value. Only the valueless form asked —
			// declareEmpty reaches rereadStandingValue and a valued one never
			// does — and the column that folds at arrival got its answer from
			// the *store*, which used to re-fold whatever array it was handed.
			// With the store folding only what a write introduces (#3888) that
			// accident is gone, so the question is asked where it belongs.
			//
			// Measured 2026-09-20 with `b=(p q r)` in front of each:
			// `typeset -i b=5` is `5 0 0` on ksh93u+ and `5 q r` on bash
			// 5.3.20, which is each column's *valueless* answer with the
			// value written over element 0 — so it is one rule and not two.
			//
			// Ahead of the value, for the same reason the attributes are:
			// the fold is about the elements the name was holding, and the
			// value replaces one of them afterwards.
			r.compoundMeetingAnAttribute(name)
			if r.unspecified {
				return r.status
			}
		}
		// Not over a name this scope already holds, which inherits nothing:
		// `f(){ local FOO=a:b; export FOO; typeset FOO; typeset -p FOO }`
		// lists `local -x FOO=a:b` in zsh 5.9.2, measured 2026-10-02, where
		// asking took the attribute off the scope's own local.
		if !df.global && !redeclared {
			r.localExportAttribute(name, df.export)
			if r.unspecified {
				// See biLocal: an unanswered axis refuses the declaration
				// rather than making it one way and saying so.
				return r.status
			}
			r.shadowedExport(name, wasExported)
		}
		// After the shadow, which is what lets the scope put back the outer
		// name's attribute rather than the one this line just gave it.
		r.setHideInScope(name, df)
		// An array letter over a reference with nothing to point at, which
		// one column reads as the reference giving way. Ahead of the store
		// below, because what it decides is whether there is a reference
		// there at all for an element to have nowhere to go through. See
		// Semantics.ArrayLetterOverAnUnaimedReferenceDropsIt.
		r.arrayLetterTakesAnUnaimedReference(name, df)
		if r.unspecified {
			return r.status
		}
		if !r.markDeclaredCompound(name, fresh, df, hasValue) {
			// One kind of array declared over the other, and the dialect
			// will not have it: the operand is refused and the next one is
			// still declared, which is the shape every other per-operand
			// refusal in this loop takes.
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			r.assignFailed = true
			continue
		}
		// A `+r` over a name the mode froze is taken and takes nothing away.
		// See Runner.restrictedFreezeIsNotTheAttribute.
		if df.readonly && df.readonlyOff && !r.restrictedFreezeIsNotTheAttribute(name) {
			if code := r.removeReadonly(name, hasValue); code != 0 {
				return code
			}
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
		}
		if hasValue && r.inconsistentTypeRefused(name, fresh, df) {
			return r.status
		}
		if r.unspecified {
			return r.status
		}
		if df.nameref && r.namerefRefusesACompoundLiteral(complaintName, name) {
			// The `n` letter beside a **parenthesized** value, which is a
			// container and not a name to point at. The refusal is reported
			// and the letter goes; the literal still lands, because the
			// column that reports this one is not the column that ends the
			// script over it. See interp/nameref.go — and note that the
			// status is carried on r.assignFailed rather than returned,
			// since a builtin answering anything but 0 is exactly what keeps
			// Runner.assignOperands from landing the literal at all.
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			df.nameref = false
		}
		if df.nameref && !r.namerefLetterIsDropped(df) {
			// The `n` letter makes the name a **reference**, and what the
			// operand carries is the name it points at rather than a value
			// to store. Ahead of every store below because none of them
			// applies: nothing is written into the parameter tables at all.
			//
			// Behind the shadow and the attributes, which is load-bearing
			// for `local -n`: the reference belongs to this binding, so the
			// caller's own name of the same spelling is untouched and gets
			// itself back on return. See interp/nameref.go.
			// A **frozen name** takes no reference, and a frozen reference
			// is not re-aimed: measured 2026-09-16 on bash 5.3.20, `v=1;
			// w=2; declare -rn r=v` then `declare -n r=w` and a bare
			// `declare -n r` both answer `declare: r: readonly variable` at
			// 1 and leave the reference aimed where it was.
			//
			// Core rather than an axis, because bash is the only column that
			// can make a frozen reference: ksh93u+ answers `typeset -rn`
			// with its usage block at 2, and no other shell on the panel
			// spells a reference at all. Asking a dialect here would be
			// asking a question only one of them can be measured on — see
			// "ask only where it matters".
			//
			// Carried *into* declareNameref rather than tested here, because
			// its order against the other two refusals is measured and the
			// bad target goes first. See there.
			frozen := r.attrHas(name, attrReadonly) && !df.readonlyOff
			// **A value an assignment prefix put here is this call's own**,
			// so a valueless `-n` adopts it — the fresh binding the
			// declaration just took is not empty, it holds what the prefix
			// displaced into it. Measured 2026-09-24 against bash 5.3.20 and
			// bash 5.3.15, which agree:
			//
			//	f() { declare -n r; declare -p r; }; r=tgt f
			//	  `declare -nx r="tgt"` — aimed at what the prefix held
			//	f() { declare -n r; }; r=/ f
			//	  `` declare: `/': invalid variable name for name reference ``
			//	r=/; f() { declare -n r; }; f
			//	  silent, because the *caller's* value is not this call's
			//
			// The third is the control and it is why `!fresh` alone is the
			// wrong test: an ordinary outer value is not adopted and a
			// prefix's is, and both make the binding fresh. See
			// prefixEntryIsInThisCell, which is the same record declareEmpty
			// reads for the value the cell kept (#4178).
			adopts := !fresh || r.prefixEntryIsInThisCell(name)
			if code := r.declareNameref(complaintName, name, value, df,
				hasValue, appends, frozen, adopts, held, fresh); code != 0 {
				status = code
				if r.ctl == controlExit {
					return r.status
				}
				r.assignFailed = true
				continue
			}
			// The readonly letter, which is marked at the *bottom* of this
			// loop — see the comment above applyAttributes, where the
			// ordering is explained — and which this branch's `continue`
			// walked past. So the one letter a reference could not carry was
			// the one whose line was below the branch, which is the shape
			// #3106 found for the export attribute a call writes.
			//
			// It is the *reference* that is frozen and not what it points
			// at, measured 2026-09-16 on bash 5.3.20: `v=1; declare -rn r=v`
			// lists `declare -nr r="v"`, refuses a re-aim with `declare: r:
			// readonly variable` at 1 and an `unset -n r` with `unset: r:
			// cannot unset: readonly variable` at 1, while `v=2` goes through
			// at 0 and `declare -p v` keeps `declare -- v="1"`. Ours wrote no
			// `r` in the letters, took the re-aim and took the unset — three
			// silent wrong answers from one missing line.
			if df.readonly && !df.readonlyOff {
				r.markReadonly(name)
			}
			continue
		}
		switch {
		case hasValue && r.arrayLiteralHiddenByQuotingUnder(name, value, appends, operandFlags.global):
			// The operand's value came out as `( … )`, and in one column a
			// declaration reads that text again as a literal rather than
			// storing it. Ahead of every store below because it is the same
			// operand read as a different thing: the branches there would put
			// the characters in element 0 and the name would look populated
			// while holding one string. See interp/quotedarrayliteral.go.
			//
			// operandGaveUpTheBuiltin and not controlExit alone: a text that
			// reached the re-read and would not parse is refused there and
			// gives up the rest of the line, so the operands behind it are
			// never reached. Reading only the exit ran on to the next one.
			if r.unspecified || r.operandGaveUpTheBuiltin() {
				return r.status
			}
		case hasValue && df.compoundVar:
			// The value on a `-C` operand is the *name of a variable to copy
			// from* rather than a value to store, and the kind travels with
			// it: `typeset -C d=c` is a compound, `typeset -C d=x` over a
			// scalar `x` is a plain scalar, and a name nobody set leaves the
			// target unset. Ahead of the append branch because that spelling
			// is not one this shell reaches — `typeset -C d+=c` is `d+:
			// invalid variable name` there. See interp/compoundcopy.go.
			r.compoundDeclarationValue(name, value)
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
		case hasValue && appends:
			// `declare a+=2` joins what the name is holding, through
			// whatever its attributes make of the join — see
			// declarationAppend. The axis that says this operand is read at
			// all was answered in builtinNames.
			if !r.declarationAppend(r.orName(valueTarget, name), value, df.global, fresh) {
				return r.status
			}
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
			if !df.global {
				r.declarationAssignmentResets(name, fresh, df.export, false)
				if r.unspecified {
					return r.status
				}
			}
		case hasValue && df.global:
			r.setGlobalVar(r.orName(valueTarget, name), value)
			if r.unspecified || r.ctl == controlExit {
				return r.status
			}
		case hasValue && slot == ArrayParameter && valueTarget == "":
			r.setDeclaredSlotArray(name, value)
		case hasValue:
			r.setVarAs(r.orName(valueTarget, name), value, assignedByDeclaration)
			if r.ctl == controlExit {
				// See biExport: the failure's status is the one that stands.
				return r.status
			}
		default:
			noLetters := declarationCarriesNoLetters(operandFlags)
			if r.deferredNameListsAsAnOperand(name, noLetters, redeclared) {
				// A parameter waiting on its first reference, named as the
				// operand of a line that carries no letters: the bare name
				// is written and nothing else happens to it. Ahead of the
				// listing below because that one asks whether the name
				// *holds* something, and this one has no cell to hold with
				// — see Runner.deferredNameListsAsAnOperand, where the ten
				// shapes are measured.
				//
				// The operand ends here, which is the half of the row that
				// is not the printing: a `declareEmpty` behind it would put
				// a stored cell under the name and turn the next listing of
				// it into an ordinary one.
				r.printf("%s\n", name)
				continue
			}
			if r.valuelessDeclarationLists(name, noLetters, redeclared) {
				// Said back and nothing more: the value is unchanged, which
				// is why this does not return — the branch below still runs
				// and still decides nothing here.
				r.listStandingDeclaration(name)
			}
			if r.unspecified {
				return r.status
			}
			// `-g` never takes a shadow, so the cell it declares into is
			// never a fresh one — which is exactly the reading that leaves a
			// standing value alone and brings only an absent name into
			// being.
			// No guard on r.unspecified beside this call. The declaration is
			// still refused as a whole — the *next* operand's
			// localExportAttribute check sees the flag and returns 2 with
			// nothing assigned — so a guard here decided nothing and was a
			// line no mutant could kill. What matters is that the refusal
			// reaches the operands after it, and
			// TestAnUnansweredInheritedTypeAxisRefusesTheNamesAfterItToo
			// pins that rather than the guard that appeared to do it.
			if !r.declarationCarriesAnArrayLiteral(name) {
				// Whether `set -a` marks the name is asked of a name this
				// line brings into being, which `-g` through a reference
				// does not do (see below). See markADeclaredNameForAllexport.
				born := r.nothingStandsUnder(name, fresh) && (!df.global || !followedAReference)
				r.declareEmpty(name, fresh, df.export || df.readonly,
					withoutMatching(df) != (declareFlags{}),
					// `-g` through a **reference** leaves the target alone.
					// Measured 2026-09-23 on bash 5.3.20, inside a function
					// with `local -n ref=var` and no `var` anywhere:
					//
					//	declare ref      declare -- var    created
					//	declare +x ref   declare -- var    created
					//	declare -g ref   var: not found    not created
					//
					// So the letter that says *where* a binding goes is also
					// the one that stops the redirect bringing a name into
					// being — the bare word and an attribute taken off both
					// reach the target and `-g` does not. Without this the
					// record landed on `var` and nameref.tests grew two
					// lines (#4376's regression).
					df.leavesAnAttribute() || (df.global && followedAReference),
					df.inherit || r.LocalInheritsTheOuterValue(), false)
				// The mark's own question can go unanswered, and unlike the
				// one above nothing after it would carry the refusal: the
				// last operand returns the line's status (#7283).
				r.markADeclaredNameForAllexport(name, born, fresh)
				if r.unspecified {
					return r.status
				}
			}
		}
		if df.readonly && !df.readonlyOff {
			r.markReadonly(name)
		}
	}
	if ended {
		// The operands that were names have been declared; now the script
		// stops, which is what the refusal above asked for.
		return r.endAfterABadName(status)
	}
	if r.assignFailed {
		// See biExport.
		return 1
	}
	// The refused operand's status, where one was refused and the dialect did
	// not end the script over it: bash reports each bad name, declares the
	// well-formed ones beside them and exits 1.
	return status
}

// arrayLetterRemoved reports whether this declaration wrote `+a` or `+A`, which
// is the only shape ArrayAttributeRemoval is about.
//
// Read off the letter and its sign rather than off f.remove, because a `+`
// belongs to the letter it was written against: `typeset +r -A m` removes the
// readonly attribute and declares a table, and f.remove alone cannot say which
// of the two the plus was for.
func (f declareFlags) arrayLetterRemoved() bool {
	for _, c := range []rune{'a', 'A'} {
		if plus, written := f.lastSign(c); written && plus {
			return true
		}
	}
	return false
}

// containerLetterRemoved is **which** container the plus letter names, which
// is not the same question arrayLetterRemoved answers: that one is whether
// there is a removal to make at all, and this one is what it is a removal of.
//
// A plus letter takes off the container it names and leaves the other kind
// standing. Measured 2026-09-27 from a script file under `env -i
// PATH=/usr/bin:/bin`, `typeset -p` behind each line:
//
//	                          zsh 5.9.2        bash 5.3.20
//	-a q; +a q                typeset q=''     declare -- q
//	-A q; +A q                typeset q=''     declare -- q
//	-a q; +A q                typeset -a q     declare -a q
//	-A q; +a q                typeset -A q     declare -A q
//
// The first two are what the letter is for and were already right; the last
// two are the pair that says the letter is read, and both columns that have
// the two letters agree on all four. bash 3.2 has no `-A` at all and ksh93u+
// refuses every plus form of either — `cannot unset attribute C or A or a` —
// so neither is evidence either way and this is a rule rather than an axis
// (#4881).
//
// Both letters written on one line takes both off, which is the one shape
// with nothing left to decide: `typeset -a a=(1 2); typeset +aA a` is
// `typeset a=”` in zsh, measured the same day.
func (f declareFlags) containerLetterRemoved() (array, table bool) {
	if plus, written := f.lastSign('a'); written && plus {
		array = true
	}
	if plus, written := f.lastSign('A'); written && plus {
		table = true
	}
	return array, table
}

// arrayAttributeRemoved does what this dialect does with a `+a` or `+A`, and
// reports whether the declaration survives it.
//
// Three readings and no default — see Semantics.ArrayAttributeRemoval for the
// rows. Two of them refuse and they refuse over different things: bash's is
// about the *name being an array* and ksh93's about the letter, so a name
// holding a scalar parts them, and ksh93's gives up the script where bash's
// costs the operand. The third takes the attribute off and leaves an empty
// scalar behind, which is a store and not a refusal.
//
// The axis is asked as soon as the letter is written and not only where the
// name is an array, because that is where the two refusing columns part; a
// dialect that spells neither letter never reaches it at all.
func (r *Runner) arrayAttributeRemoved(name string, f declareFlags) bool {
	if !f.arrayLetterRemoved() {
		return true
	}
	p := r.arrayAttributeRemoval()
	if p == ArrayAttributeRemovalEndsTheScript {
		r.fatal("%s\n", Wording(r.diag().ArrayAttributeNotRemovable,
			"%[2]s: %[1]s: cannot destroy array variables in this way", name, r.inBuiltin))
		return false
	}
	if !r.arrayDeclared(name) && !r.assocDeclared(name) {
		// Nothing to take off. Both remaining readings are silent here, which
		// is measured: `typeset +A s` over a scalar and over a name that does
		// not exist is status 0 in bash and zsh alike.
		return true
	}
	switch p {
	case ArrayAttributeRemovalRefusedForAnArray:
		return r.refuseArrayAttributeRemoval(name)
	case ArrayAttributeRemovalEmptiesTheName:
		// The attribute comes off and the name is an empty scalar — not the
		// other kind of container and not the elements as a string. Measured:
		// `typeset -A a; a[x]=1; typeset +A a; typeset -p a` lists
		// `typeset a=''` in zsh 5.9.2.
		//
		// **The letter that was written decides which container goes**, and
		// the other one stands: `typeset -a q; typeset +A q` is still
		// `typeset -a q` and `typeset -A q; typeset +a q` is still
		// `typeset -A q`, in zsh and in bash 5.3 alike. Taking both off
		// whichever letter was written made either plus form empty the name,
		// so a script that removed the attribute it had not got lost the one
		// it had (#4881). See declareFlags.containerLetterRemoved.
		array, table := f.containerLetterRemoved()
		if array && !r.arrayDeclared(name) && !table {
			return true
		}
		if table && !r.assocDeclared(name) && !array {
			return true
		}
		if array {
			r.arraysDel(name)
		}
		if table {
			r.dropAssocTable(name)
		}
		r.setVar(name, "")
	}
	return true
}

// refuseArrayAttributeRemoval writes the sentence and costs the operand and the
// builtin's status, which is the shape every other declaration refusal has.
//
// The reading that gives up the script writes the same sentence through
// Runner.fatal instead; see Semantics.ArrayAttributeRemoval for why the
// fatality is a value of the policy rather than a field beside it.
func (r *Runner) refuseArrayAttributeRemoval(name string) bool {
	r.diagf("%s\n", Wording(r.diag().ArrayAttributeNotRemovable,
		"%[2]s: %[1]s: cannot destroy array variables in this way", name, r.inBuiltin))
	r.status, r.assignFailed = 1, true
	return false
}

// markDeclaredCompound gives a name the array attribute its declaration named,
// and it is one function because there are three declaration loops and they
// disagreed about it.
//
// `-a` and `-A` name two kinds of array and a name is one kind at a time, so
// the indexed mark goes first and a line carrying both letters is the table —
// which is the order the stores themselves enforce, since markIndexed leaves a
// declared table alone. `+a` and `+A` do nothing rather than removing: two of
// the three shells with the attribute refuse to take it off a name, the same
// shape `+r` already has.
//
// Called *after* the shadow, which is what makes `typeset -A m` inside a
// function declare a local table and the caller's absence come back when it
// returns — and, under `-g`, after the shadow that was deliberately not taken,
// which is what leaves the table on the global cell where the function's
// return cannot reach it.
//
// Being that step, it is also where a fresh cell gives up the compound the
// outer name held — see freshcell.go. That has to happen before the letters
// are read and not after: markIndexed leaves a name that is already an array
// alone, so `local -a arr` over a caller's array marked nothing and kept the
// caller's elements, and a drop afterwards would have taken away the very
// array the letter had just declared.
//
// **`local` had the table's half of this and not the array's** (#1535), and
// that is why it is a function now rather than two `if`s copied into each
// loop. A valueless declaration that never marked the name went on to
// declareEmpty, which sets a *scalar* empty — so `local -a opts` left `opts`
// holding the empty string where `typeset -a opts` on the very next line left
// an array. Nothing said so: `${#opts}` is 0 either way and `${opts[@]}` is
// one empty element against none, so the name a script had declared as an
// array was a string for the rest of the function and every later read of it
// was a plausible answer to the wrong question. The panel is unanimous that
// it is not — `f() { local -a a; echo ${#a[@]}; }` is 0 in bash 5.3.15,
// bash 3.2.57 and zsh 5.9.2, and the ksh93 spelling `typeset -a a` is 0 too,
// where a one-element scalar answers 1.
func (r *Runner) markDeclaredCompound(name string, fresh bool, f declareFlags, hasValue bool) bool {
	// A declaration is a write, so a produced parameter `unset` ended is an
	// ordinary name before this asks what kind of compound it holds — or
	// `unset GROUPS; declare -A GROUPS` refuses to convert the producer's
	// array. See Runner.endProducerUnsetEnded.
	r.endProducerUnsetEnded(name)
	// Ahead of the `remove` return, because a fresh cell holds nothing
	// whatever the declaration's letters say: `local +a arr` is still a
	// declaration into a cell this call made.
	// `!declarationInherits` because a declaration that asked for the
	// enclosing binding is not building an empty cell: the compound it would
	// drop is the one it was handed. Measured 2026-09-17 on bash 5.3.20 with
	// `localvar_inherit` on — `declare -a a=(x y); f(){ declare -A a; }` is
	// `cannot convert indexed to associative array` there, which is the
	// check one line below reading the array this would otherwise have taken
	// away. See localinherit.go.
	r.dropTheOuterCompound(name, fresh && !r.declarationInherits(f))
	if !r.arrayAttributeRemoved(name, f) {
		return false
	}
	// A plus line declares no container, unless the container letter itself
	// was written under a minus on it: `declare -a +x s` is an array in bash
	// and zsh both (#5673).
	addsAContainer := (f.array && !f.letterOff('a')) || (f.assoc && !f.letterOff('A'))
	if f.remove && !addsAContainer {
		return true
	}
	if r.typeLetterTakesTheCompoundLetter(f) {
		// The declaration wrote both a numeric type letter and a container
		// one, and in this dialect the type wins: the name is a scalar of
		// that type and no compound is declared at all.
		return true
	}
	if r.unspecified {
		return true
	}
	if !r.compoundKindChanged(name, f, hasValue) {
		return false
	}
	if r.unspecified {
		return true
	}
	if f.compoundVar {
		// Ahead of both container letters because it is neither of them, and
		// because it takes whatever the name held: measured 2026-09-13 on
		// ksh93u+, `c=1; typeset -C c` lists `typeset -C c=()` — the scalar
		// is discarded rather than becoming a first member, which is the
		// answer no ScalarUnderACompound policy spells. So this asks no axis:
		// one dialect has the letter and it has one answer.
		r.markCompoundVariable(name)
		return true
	}
	if f.array {
		if r.literalOperands[name] {
			// The indexed letter and an array literal on one command, which
			// is the shape whose subscripts go back to being expressions —
			// see Runner.indexedLetterHere. Recorded here rather than
			// inferred later because the operand assignment cannot see the
			// letters: the parser hands the utility the bare name.
			if r.indexedLetterHere == nil {
				r.indexedLetterHere = map[string]bool{}
			}
			r.indexedLetterHere[name] = true
		}
		v, p := r.declaredCompoundOverAScalar(name, f, r.sem().ScalarUnderAnArrayDeclaration,
			"an array declaration over a name already holding a scalar")
		switch p {
		case ScalarUnderACompoundBecomesTheFirstElement:
			r.markIndexed(name)
			r.storeArray(name, ArrayOf(Scalar(v)))
		case ScalarUnderACompoundDiscardsIt:
			r.markIndexed(name)
		case ScalarUnderACompoundStaysAScalar:
			// The declaration records nothing and converts nothing: the name
			// is the scalar it was. Not the same as promoting it, even where
			// a scalar answers `${b[0]}` and `${#b[@]}` as an array of one
			// would — a bare `typeset -a` afterwards does not list the name.
		}
		if f.emptiedArray && r.arrayDeclared(name) && r.arraysAt(name).Len() == 0 {
			// The brackets of a valueless operand named an element past the
			// first, and the array is left holding none: it is the array
			// that has held one. Measured 2026-10-15 on ksh93u+ 2012-08-01,
			// `typeset x[1]`, `readonly x[1]` and `export x[1]` over a name
			// with no value, or over a declared-only array, each list
			// `x=([0]=)` with `${#x[@]}` 0 and `${x[0]-U}` U — which is this
			// state's listing, count and read — and `x=q` after it lists
			// `(q)` rather than the scalar a never-held array lists. See
			// valuelessSubscriptedOperand.
			r.attrSet(name, attrHeldAnElement)
		}
	}
	if f.assoc {
		if r.literalOperands[name] {
			// The table letter and a literal on one command — the shape one
			// dialect refuses a bare-word literal in outright, where the
			// same literal written as a plain assignment converts the name.
			// Recorded here for the same reason indexedLetterHere is: the
			// operand assignment is handed the bare name and cannot see the
			// letters. See Runner.tableLetterHere.
			if r.tableLetterHere == nil {
				r.tableLetterHere = map[string]bool{}
			}
			r.tableLetterHere[name] = true
		}
		v, p := r.declaredCompoundOverAScalar(name, f, r.sem().ScalarUnderATableDeclaration,
			"a table declaration over a name already holding a scalar")
		switch p {
		case ScalarUnderACompoundBecomesTheFirstElement:
			r.markAssoc(name)
			// Under the key `0`, which is a key like any other and is what
			// both promoting shells write — `a=1; typeset -A a` lists as
			// `declare -A a=([0]="1" )` in bash and `typeset -A a=([0]=1)` in
			// ksh93. The array base plays no part: a table has no positions.
			r.setAssocElem(name, "0", v)
		case ScalarUnderACompoundDiscardsIt:
			r.markAssoc(name)
		case ScalarUnderACompoundStaysAScalar:
			// No dialect measured answers the table letter this way; the
			// value exists because the two letters share one policy and
			// ksh93 answers them differently.
		}
	}
	return true
}

// compoundKindChanged is a declaration naming one kind of array over a name
// that is already the *other* kind, and it reports whether the declaration may
// go on — see Semantics.TableUnderAnArrayDeclaration and
// ArrayUnderATableDeclaration, where the four answers and the panel are.
//
// **Three shapes and two of them are asked here.** A declaration carrying no
// value of its own is what TableUnderAnArrayDeclaration and
// ArrayUnderATableDeclaration answer; a declaration carrying an **array
// literal** is a second question the panel splits differently, and it is
// TableUnderAnArrayLiteralDeclaration and ArrayUnderATableLiteralDeclaration's
// — ksh93 ends the script over the valueless array letter and converts the
// literal without a word, so no one field could hold both of its answers.
// bash's sentence for the literal form names no builtin, which is the tell
// that the complaint comes from the assignment rather than from the utility,
// and its refusal gives up the rest of the command list where the valueless
// one runs the next command on it (#2287).
//
// The third shape is a declaration carrying a **scalar** value — `typeset -a
// h=x` over a table — and it is deliberately left where it was: the columns
// move again under it (zsh calls it an inconsistent type, ksh93 ends the
// script, bash refuses under the builtin's name), so it is a third field's
// question and not this one's.
//
// A name that is neither compound, or is already the kind being declared,
// asks nothing: `typeset -A m; typeset -A m` is a redeclaration in every
// column and `typeset -a b` over a scalar is ScalarUnderAnArrayDeclaration.
func (r *Runner) compoundKindChanged(name string, f declareFlags, hasValue bool) bool {
	// literalOperands beside hasValue, because an *array literal* operand is
	// not a `name=value` word: `typeset -a h=(x)` reaches the loop as the
	// bare name with the parentheses held aside, so the string would say the
	// operand carried nothing.
	if r.literalOperands[name] {
		return r.compoundKindChangedByALiteral(name, f)
	}
	if hasValue {
		return true
	}
	switch {
	case f.array && r.assocDeclared(name):
		return r.changeCompoundKind(name, r.sem().TableUnderAnArrayDeclaration,
			"an array declaration over a name already declared a table",
			compoundKindRefusal{
				atTheAssignment: r.diag().CannotConvertTableToArray,
				fallback:        "%[2]s: %[1]s: cannot convert associative to indexed array",
			},
			func() { r.tableBecomesAnArray(name) })
	case f.assoc && r.arrayDeclared(name):
		return r.changeCompoundKind(name, r.sem().ArrayUnderATableDeclaration,
			"a table declaration over a name already holding an array",
			compoundKindRefusal{
				atTheAssignment: r.diag().CannotConvertArrayToTable,
				fallback:        "%[2]s: %[1]s: cannot convert indexed to associative array",
			},
			func() { r.arrayBecomesATable(name) })
	}
	return true
}

// compoundKindChangedByALiteral is compoundKindChanged for the shape whose
// value is a declaration's own array literal, which the panel answers
// differently — see TableUnderAnArrayLiteralDeclaration for the rows.
//
// The converting answer **empties** the name in both directions and does not
// carry the old elements across the way the valueless table letter does in one
// column: the literal is an assignment and it replaces what it lands on.
// Measured 2026-09-12, `typeset -a a=(x y); typeset -A a=([k]=v)` lists
// `typeset -A a=([k]=v)` in ksh93 and zsh alike, where the valueless `typeset
// -A a` lists `typeset -A a=([0]=x [1]=y)` in ksh93.
//
// The conversion happens here and the literal is stored by the branch below,
// so this only has to take the old kind away: leaving the table standing is
// what made `typeset -A h; typeset -a h=(x)` store the literal's *word* as a
// key and report success, which is nobody's answer.
func (r *Runner) compoundKindChangedByALiteral(name string, f declareFlags) bool {
	switch {
	case f.array && r.assocDeclared(name):
		return r.changeCompoundKind(name, r.sem().TableUnderAnArrayLiteralDeclaration,
			"an array literal declaration over a name already declared a table",
			compoundKindRefusal{
				atTheAssignment: r.diag().CannotConvertTableToArrayAtTheAssignment,
				fallback:        "%[1]s: cannot convert associative to indexed array",
				// The builtin's own sentence behind the assignment's, for
				// the one shape that writes both — see changeCompoundKind.
				underTheBuiltin: r.diag().CannotConvertTableToArray,
				builtinFallback: "%[2]s: %[1]s: cannot convert associative to indexed array",
			},
			func() { r.compoundKindEmptied(name, false) })
	case f.assoc && r.arrayDeclared(name):
		return r.changeCompoundKind(name, r.sem().ArrayUnderATableLiteralDeclaration,
			"a table literal declaration over a name already holding an array",
			compoundKindRefusal{
				atTheAssignment: r.diag().CannotConvertArrayToTableAtTheAssignment,
				fallback:        "%[1]s: cannot convert indexed to associative array",
				underTheBuiltin: r.diag().CannotConvertArrayToTable,
				builtinFallback: "%[2]s: %[1]s: cannot convert indexed to associative array",
			},
			func() { r.compoundKindEmptied(name, true) })
	}
	return true
}

// compoundKindEmptied takes the compound a name is holding away and marks it
// the other kind, with nothing under it for the literal to land beside.
//
// One function for both directions, unlike tableBecomesAnArray and
// arrayBecomesATable, because the literal form has no elements question to
// part them: neither converting column keeps anything.
func (r *Runner) compoundKindEmptied(name string, toTable bool) {
	r.arraysDel(name)
	r.dropAssocTable(name)
	if toTable {
		r.markAssoc(name)
		return
	}
	r.markIndexed(name)
}

// compoundKindRefusal is what a refused conversion writes. Two sentences,
// because the *literal* form's refusal is two inside a function and the
// valueless form's is one everywhere — see changeCompoundKind's
// CompoundKindChangeAbandonsTheLine branch, which is the only reader of the
// second pair.
//
// A struct rather than four more parameters, because the two pairs are the
// same shape and a caller passing them positionally is a caller that can swap
// them silently: what it costs is a sentence under the wrong name, which is
// exactly the class of mistake the wordings exist to prevent.
type compoundKindRefusal struct {
	// atTheAssignment is the sentence the *assignment* raises, and fallback
	// is the substrate's own wording for it.
	atTheAssignment, fallback string
	// underTheBuiltin is the sentence the *builtin* raises afterwards, which
	// the valueless form has as its only sentence and the literal form has
	// as its second one. Empty where there is no second sentence to write.
	underTheBuiltin, builtinFallback string
}

// changeCompoundKind resolves one of the two axes and does what it says,
// reporting whether the declaration survives it.
func (r *Runner) changeCompoundKind(name string, p CompoundKindChangePolicy,
	what string, say compoundKindRefusal, convert func(),
) bool {
	wording, fallback := say.atTheAssignment, say.fallback
	switch p {
	case CompoundKindChangeRefused:
		r.diagf("%s\n", Wording(wording, fallback, name, r.inBuiltin))
		// The refusal costs the operand and the builtin's status, and
		// nothing else: measured, `declare -A h; declare -a h; echo A`
		// prints the sentence, then `A`, and `$?` is 1 in between.
		r.assignFailed = true
		return false
	case CompoundKindChangeEndsTheScript:
		r.fatal("%s\n", Wording(wording, fallback, name, r.inBuiltin))
		return false
	case CompoundKindChangeAbandonsTheLine:
		if fn := r.inFunc; fn != "" && say.underTheBuiltin != "" {
			// **Inside a function it is two sentences and the line is not
			// given up.** Measured 2026-09-21, `env -i PATH=/usr/bin:/bin
			// LC_ALL=C` with a scratch HOME, from a script file, on bash
			// 5.3.20, with `declare -a u=(1 2)` already in place:
			//
			//	declare -A u=([k]=v)                one sentence, no word in
			//	                                    front, the line given up
			//	eee() { declare -gA u=([k]=v); }    eee: u: cannot convert …
			//	                                    declare: u: cannot convert …
			//	                                    and `echo` behind the `;`
			//	                                    runs, at 1
			//	the same from a nested call          the **innermost**
			//	                                    function's name
			//	the same inside `( … )`              the same two sentences
			//
			// So the word in front of the assignment's sentence is the
			// running function's — the same slot the builtin's name fills
			// in the valueless form's wording, which is why one template
			// serves both — and the builtin then raises its own refusal
			// behind it. The line is given up at the top level and not in a
			// function, which #4049 recorded the other way round: it read
			// the `echo` behind the `;` as not running in either shell, and
			// it runs in bash.
			r.diagf("%s: %s\n", fn, Wording(wording, fallback, name, r.inBuiltin))
			r.diagf("%s\n", Wording(say.underTheBuiltin, say.builtinFallback, name, r.inBuiltin))
			r.status, r.assignFailed = 1, true
			return false
		}
		// The refusal costs the operand, the status and the rest of the
		// command list — and not the input. Measured 2026-09-12, the same
		// four commands after this one print nothing when they are separated
		// by `;` and all of it when they are separated by newlines, by both
		// invocation routes; see CompoundKindChangeAbandonsTheLine, and
		// refuseReadonly, which reaches controlAbandon for the same reading.
		r.diagf("%s\n", Wording(wording, fallback, name, r.inBuiltin))
		r.status, r.assignFailed = 1, true
		r.abandonTheCommand()
		return false
	case CompoundKindChangeKeepsTheElements, CompoundKindChangeEmptiesTheName:
		convert()
		return true
	}
	r.diagf("%s\n", r.unanswered(what))
	r.status = 2
	r.unspecified = true
	return false
}

// tableBecomesAnArray is the converting answer for `typeset -a` over a table.
//
// Only the emptying column reaches it — no shell measured carries a table's
// values over to an indexed array, there being no order to carry them in —
// so the table goes and an empty array takes its place.
func (r *Runner) tableBecomesAnArray(name string) {
	r.dropAssocTable(name)
	r.markIndexed(name)
}

// arrayBecomesATable is the converting answer for `typeset -A` over an array,
// and the two converting columns part over what happens to the elements.
//
// ksh93 carries them across under the keys `0`, `1`, … — measured
// 2026-09-12, `typeset -a a=(x y); typeset -A a` lists `typeset -A a=([0]=x
// [1]=y)` and `${a[0]}` reads `x` afterwards, so they are really there and
// not merely printed. zsh takes them away.
//
// The keys are the *subscripts* the array held and not a run from zero, so a
// sparse array keeps its gaps as the keys it had.
func (r *Runner) arrayBecomesATable(name string) {
	kept := r.sem().ArrayUnderATableDeclaration == CompoundKindChangeKeepsTheElements
	held := r.arraysAt(name)
	r.arraysDel(name)
	r.markAssoc(name)
	if !kept {
		return
	}
	for idx, v := range held.All() {
		r.setAssocElem(name, itoa(idx), v.scalar())
	}
}

// arrayDeclared reports whether the name is holding an indexed array, which
// is the question assocDeclared asks about the other kind.
func (r *Runner) arrayDeclared(name string) bool {
	if _, produced := r.arrayProducersLookup(name); produced {
		return true
	}
	// And the pipeline record, which is produced by a path of its own: a
	// declaration of it declares nothing new. Measured 2026-10-05 on bash
	// 5.3.20, `declare -a PIPESTATUS=(z); declare -p PIPESTATUS` is
	// `declare -a PIPESTATUS=([0]="0")`, where an empty array declared over
	// the record here hid it and listed `declare -a PIPESTATUS` (#6053).
	if _, produced := r.pipelineStatuses(name); produced {
		return true
	}
	_, ok := r.arraysLookup(name)
	return ok
}

// typeLetterTakesTheCompoundLetter reports whether a declaration writing both
// a numeric type letter and a container letter declares no container at all —
// see Semantics.NumericAttributeReplacesTheArrayAttribute.
//
// Asked only where both were written, which is the narrowest point the
// answers differ: `typeset -a arr` and `typeset -i n` raise no question
// between them.
//
// Both container letters, because the shell that says yes says it of both:
// `typeset -ia z` and `typeset -iA m` are each `typeset -i …=0` there.
func (r *Runner) typeLetterTakesTheCompoundLetter(f declareFlags) bool {
	if !f.array && !f.assoc {
		return false
	}
	if !f.integer && !f.float {
		return false
	}
	return r.ask(r.sem().NumericAttributeReplacesTheArrayAttribute,
		"a numeric type letter taking the array letter off the same declaration")
}

// declaredCompoundOverAScalar resolves ScalarUnderAnArrayDeclaration or
// ScalarUnderATableDeclaration for one name, and hands back the value the
// promoting answer keeps.
//
// The dialect is asked only where there is a scalar to make something of, and
// that is not a shortcut: an *unset* name is unanimous — `unset b; typeset -a
// b` is an array of no elements in bash, ksh93 and zsh alike — and so is a
// name already holding an array or a table, which every column leaves standing
// exactly as it is. Asking anyway would refuse `typeset -a opts` under a
// dialect that has no answer to a question `typeset -a opts` does not raise.
//
// A *produced* array is not a scalar to be converted either: it has the
// attribute already, and markIndexed leaves it to its producer.
//
// Nor is a value standing in a cell this scope has made *local*. A local
// declaration builds the array cell rather than converting one, and that is
// measured rather than assumed: bash promotes at the top level and through
// `-g` — `b=1; typeset -a b` and `b=1; f() { typeset -ga b; }; f` both list
// `declare -a b=([0]="1")` — and empties under every local spelling, with
// `f() { local b=1; local -a b; }`, `local b=1; declare -a b` and
// `local b=1; typeset -a b` all `declare -a b=()`. The shadow being *fresh*
// is not what decides it: `local b=1` has already taken the copy, and the
// second declaration on the next line empties the cell anyway. Nor is it the
// letter's doing in general — `local b=1; local -i b` keeps the `1` — so what
// is new is the array cell in particular.
//
// No dialect is asked, because none of them disagrees here: zsh discards a
// held scalar wherever it finds one, and ksh93's `typeset` inside a plain
// function declares nothing local at all, so the two shells with an answer of
// their own reach the same place by their own route.
func (r *Runner) declaredCompoundOverAScalar(
	name string,
	f declareFlags,
	p ScalarUnderACompoundPolicy,
	what string,
) (string, ScalarUnderACompoundPolicy) {
	if _, ok := r.arraysLookup(name); ok {
		return "", ScalarUnderACompoundDiscardsIt
	}
	if r.assocDeclared(name) {
		return "", ScalarUnderACompoundDiscardsIt
	}
	if _, produced := r.arrayProducersLookup(name); produced {
		return "", ScalarUnderACompoundDiscardsIt
	}
	if r.isCompoundVariable(name) {
		// ksh93's fourth kind is not a scalar either, and a container letter
		// over one discards it whole: measured 2026-09-13, `c=(a=1); typeset
		// -a c` is `typeset -a c` there with no members left, and `typeset -A
		// c` is `typeset -A c=()`. Ahead of getVar, which is what makes this
		// a line rather than a fall-through — a compound *does* answer a
		// value, its whole tree laid out over several lines, and reading it
		// here would have made that text the new array's first element.
		return "", ScalarUnderACompoundDiscardsIt
	}
	// `!f.global` because a `-g` declaration is not a local one whatever the
	// scope has shadowed. It is deliberately unpinned: the only shape that
	// tells it from `r.localCell(name)` alone is a `-g` letter written where
	// the name is *also* locally shadowed, and that shape already answers
	// wrong here for a reason of its own — `b=1; f() { local b=2; typeset -ga
	// b; }; f` leaves bash's *global* an array of `1` and its local the
	// scalar `2` untouched, where this engine writes the local cell and never
	// reaches the global array at all. A test would have to pin that wrong
	// answer to reach the term. See the mutation note in the pull request.
	// Unless this very declaration asked for the enclosing binding, in which
	// case the cell is *not* being built empty and the scalar standing in it
	// is the one it was handed. Measured 2026-09-17 on bash 5.3.20: with
	// `localvar_inherit` on, `declare -i n=5; f(){ local -a n; declare -p n;
	// }` is `declare -ai n=([0]="5")`, where the same line with the option
	// off is `declare -ai n=()`. So the sentence above — "a local
	// declaration builds the array cell rather than converting one" — holds
	// exactly where the cell is built, and this is the one request that says
	// it is not. See localinherit.go.
	if !f.global && r.localCell(name) && !r.declarationInherits(f) {
		return "", ScalarUnderACompoundDiscardsIt
	}
	// getVar rather than Runner.Vars, for the reason appendedOverAScalar
	// gives: a name the script was *started* with reads back through the
	// environment, and it is a value the name is holding like any other.
	v, held := r.getVar(name)
	if !held {
		return "", ScalarUnderACompoundDiscardsIt
	}
	return v, r.scalarUnderACompound(p, what)
}

// localCell reports whether the innermost scope has already taken the name
// over, so the cell a declaration is about to write is this function's own.
//
// shadow's `fresh` answers a narrower question — whether the copy was taken
// on *this* line — and a name declared twice in one function needs the wider
// one.
func (r *Runner) localCell(name string) bool {
	if len(r.scopes) == 0 {
		return false
	}
	return r.scopes[len(r.scopes)-1].shadowsValue(name)
}

// localDescribesTheBinding reports whether *some* live scope has taken the
// name over, so the cell being read belongs to a function call rather than to
// the shell itself — this one or one that is still on the stack below it.
//
// This is a different question from localCell's and it has exactly one
// caller: the word a type query writes. Measured on zsh 5.9.2, 2026-09-27,
// three frames deep —
//
//	inner() { print "inner: ${(t)ht}" }
//	outer() { inner }
//	top()   { typeset -a ht=(top level); outer }
//	top                                        inner: array-local
//
// and a true global read the same way is plain `array`, so the word is about
// whether the binding is any call's and not about whose.
//
// **A listing is not this question and must not be given this answer.** In
// that same callee `typeset -p ht` writes `typeset -g -a ht=( top level )` in
// the reference — so the shell's own two answers disagree about one binding,
// and a fix keyed on making them agree would make the listing wrong. That is
// why this stands beside localCell rather than widening it: localCell is what
// a *declaration* asks, and a declaration lands in the innermost scope.
// **A scope that displaced the name on the *partner's* behalf is not one of
// them**, which is the last paragraph and the one that is not about scopes at
// all. A local of one half of one of the shell's own ties displaces the other
// half with it — see interp/tielocal.go, where that rule and the values that
// depend on it live — and the word does not call the half nobody named local.
// Measured 2026-09-27: `f(){ typeset PATH; print ${(t)path} }` is
// `array-tied-special` in the reference where `f(){ typeset path; … }` is
// `array-local-tied-special` (#4875). It is a **skip** and not a stop, which
// is measured too: an enclosing call that really declared the name is still
// the binding's local, so `f(){ typeset path; g }; g(){ typeset PATH; print
// ${(t)path} }` is `array-local-tied-special`.
func (r *Runner) localDescribesTheBinding(name string) bool {
	for i := len(r.scopes) - 1; i >= 0; i-- {
		sc := r.scopes[i]
		if sn, sealed := sc.privateSealed[name]; sealed {
			// This frame is looking *past* an enclosing call's private at
			// whatever that declaration displaced, so neither this scope nor
			// the one holding the private describes the binding being read.
			// Measured on zsh 5.9.2, 2026-09-27, with the module loaded:
			// `v=9; g(){ print ${(t)v} }; f(){ private v=1; g }; f` is plain
			// `scalar` there, where the same pair with `local v=1` is
			// `scalar-local`. The walk therefore resumes outside the holder
			// rather than stopping, since what the private displaced may be
			// a *caller's* local and is then local like any other.
			j := i - 1
			for j >= 0 && r.scopes[j] != sn.holder {
				j--
			}
			i = j
			continue
		}
		if sc.shadowsValue(name) {
			if sc.flag(flagTieMirrorOnly, name) {
				// The partner's displacement, which is not a declaration of
				// this name — see the last paragraph above, and
				// flagTieMirrorOnly for what writes the entry.
				continue
			}
			return true
		}
	}
	return false
}

// inconsistentTypeRefused reports whether a declaration's plain word is
// refused for landing on a cell that is really holding an array or a keyed
// table, having said so and ended the script — see
// Semantics.ScalarOverACompoundIsAnInconsistentType.
//
// `fresh` is the shadow's answer and is what separates the two shapes that
// look alike: a declaration inside a function writes a cell it has just made,
// which holds nothing whatever the caller left, so `f(){ local b=q; }` over a
// caller's array is taken in every column. What is refused is a declaration
// reaching a cell that is *really* compound, which is what the top level and
// `-g` have in common.
//
// One gate for `typeset`, `local`, `readonly` and `export` alike, because the
// shell that refuses refuses all four in the same words with its own name in
// the location.
//
// **A numeric type letter is not a plain word**, and that is measured rather
// than reasoned: 2026-09-12 on zsh 5.9.2, `typeset -a q=(a); typeset -gi q=4`
// lists `typeset -i q=4` and the `-F` spelling lists `typeset -F
// q=4.0000000000`, where the identical line with `-x`, `-l`, `-r` or `-U` on
// it is `q: inconsistent type for assignment` and so is the letterless
// `typeset -g q=4`. A table converts the same way. So what the refusal is
// about is a declaration that says nothing about the name's *type* landing on
// a compound cell — a letter that names one is a retype and is taken.
//
// This is the same rule the freeze half records from the other side, and it is
// why the two are not one field: see numericTypeLetterRetypesFrozen, whose
// `typeset -ar q=(a); typeset -gi q=4` row reaches this gate first and would
// have been refused here with the freeze already stood down.
func (r *Runner) inconsistentTypeRefused(name string, fresh bool, f declareFlags) bool {
	// A fresh local holds nothing an outer cell held, so a plain word over
	// it declares a scalar — unless the line's own array letter is what made
	// it a container, which is the same refusal at any depth: `f(){ local -a
	// x=/y }` is `x: inconsistent type for assignment` in zsh 5.9.2 exactly
	// as `typeset -a x=/y` is at the top, and so is `local -a path=/x`
	// (#5605).
	if (fresh && !f.array) || !r.compoundCell(name) {
		return false
	}
	if f.namesANumericType() {
		return false
	}
	if !r.ask(r.sem().ScalarOverACompoundIsAnInconsistentType,
		"a plain word declared over a name holding an array") {
		return false
	}
	return r.refuseInconsistentType(name)
}

// typeLetterOverAnArrayLiteralRefused reports whether a declaration is refused
// for naming a *type* — the integer or the float letter — while assigning an
// array literal to the same name, having said so and ended the script. See
// Semantics.TypeLetterAndAnArrayLiteralIsAnInconsistentType.
//
// The letter on this line and not the attribute the name is carrying, which is
// what the measurement says: `typeset -i z; typeset z=(1 2)` is taken in the
// shell that refuses, so a check against attrInteger would refuse a line that
// shell writes an array for.
//
// One gate for `typeset`, `local`, `readonly` and `export` alike, because the
// shell that refuses refuses all four in the same words with its own name in
// the location — the same shape inconsistentTypeRefused already has, and they
// share the sentence for the same reason.
//
// Which of two sentences it writes is the name's: one that already holds a
// value that is not an array, in the cell this declaration lands on, is told
// so in Diagnostics.TypeLetterOverAHeldName's words (#6566).
func (r *Runner) typeLetterOverAnArrayLiteralRefused(name string, f declareFlags) bool {
	if !r.literalOperands[name] || !f.numericLetterAdded() {
		return false
	}
	if !f.integer && !f.float {
		return false
	}
	if !r.ask(r.sem().TypeLetterAndAnArrayLiteralIsAnInconsistentType,
		"a type letter on a declaration whose value is an array literal") {
		return false
	}
	if words := r.diag().TypeLetterOverAHeldName; words != "" && r.typeLetterLandsOnAHeldScalar(name, f) {
		r.fatal("%s\n", Wording(words, "%s: can't assign array value to non-array", name))
		return true
	}
	return r.refuseInconsistentType(name)
}

// numericLetterAdded reports whether this line adds a numeric type: an `i`,
// `F` or `E` written under a minus. The letter's own sign and not the line's
// last one, which is what f.remove holds: measured 2026-10-15 on zsh 5.9.2,
// `typeset -i +r v=(x)` is refused as `-i v=(x)` is, where `typeset +i
// v=(x)` writes the array (#6566). A line that recorded no numeric letter at
// all falls back to the line's sign.
func (f declareFlags) numericLetterAdded() bool {
	written := false
	for i, c := range f.letters {
		if c != 'i' && c != 'F' && c != 'E' {
			continue
		}
		written = true
		if i < len(f.letterSigns) && f.letterSigns[i] == '-' {
			return true
		}
	}
	return !written && !f.remove
}

// typeLetterLandsOnAHeldScalar reports whether a declaration lands on a cell
// that already holds a value that is not an array: the name holds one, and the
// declaration writes that cell rather than a fresh local in front of it. Asked
// before the declaration has made its local, which is why the second half is
// worked out here rather than read from the shadow: a declaration inside a
// function makes a fresh local unless it says `-g` or the call has one already.
func (r *Runner) typeLetterLandsOnAHeldScalar(name string, f declareFlags) bool {
	if !r.declaredNameHolds(name) || r.compoundCell(name) {
		return false
	}
	return len(r.scopes) == 0 || f.global || r.localInTheInnermostScope(name)
}

// refuseInconsistentType writes the one sentence two questions reach and ends
// the script. Folded out of the two rather than written twice: the wording is
// the dialect's and there is one of it.
func (r *Runner) refuseInconsistentType(name string) bool {
	r.fatal("%s\n", Wording(r.diag().InconsistentType,
		"%s: inconsistent type for assignment", name))
	return true
}

// compoundCell reports whether the name is really holding an array or a keyed
// table right now — not merely carrying the attribute, and not a name a
// declaration has hidden.
func (r *Runner) compoundCell(name string) bool {
	if r.attrHas(name, attrRemoved) {
		return false
	}
	if _, ok := r.arraysLookup(name); ok {
		return true
	}
	_, ok := r.assocsLookup(name)
	return ok
}

// exportLetterDeclaresAGlobal reports whether the `x` letter on this
// declaration also asks for `-g` — see
// Semantics.ExportLetterDeclaresAGlobal.
//
// Asked at the narrowest point the two shells part company, which is three
// conditions deep and each of them was measured:
//
//   - Inside a function. At the top level a declaration reaches the global
//     cell under either answer, so there is nothing to choose between.
//   - Where the letter was written. `typeset -i v=1` and the bare word take
//     the scope every shell gives them.
//   - Where the name is not *already* local to this scope. The shell that
//     answers yes exempts one it has been told about: `f(){ local m=1;
//     typeset -x m; }` leaves the caller's m alone there, so the letter says
//     where a declaration lands and not what it does to a name already here.
//
// `local` never comes through here **from the ordinary loop**, which was the
// fourth condition and was structural rather than a test: biLocal has its own
// loop, and the shell that answers yes exempts that word by name. Since #5095
// both words reach one tie helper, so for that construct the exemption is a
// test — see Runner.tieTakesAGlobal, which is the only other caller.
func (r *Runner) exportLetterDeclaresAGlobal(name string, f declareFlags) bool {
	if !f.export || len(r.scopes) == 0 || f.globalOff {
		// `+g` asks for the local outright: measured 2026-10-02 on zsh
		// 5.9.2, `f(){ typeset +g -x v=1 }` leaves `v` local and exported
		// with GLOBAL_EXPORT on and off alike (#5155).
		return false
	}
	if r.localCell(name) {
		return false
	}
	return r.ask(r.sem().ExportLetterDeclaresAGlobal,
		"the export letter on a declaration reaching past the function")
}

// integerComesOff is whether this declaration's letters ask for the integer
// attribute to come off.
//
// The sign of the last `i` *letter* rather than of the last option word, which
// is the distinction readonlyOff already draws and for the same reason:
// `typeset -i +x n` is a declaration of an integer that is not exported, and
// reading the word's sign made it a request to stop being one.
//
// A `-i` before a `+i` is one dialect's exception and is asked of the dialect.
// See Semantics.EarlierIntegerLetterKeepsTheAttribute, where the panel is.
func (f declareFlags) integerComesOff() bool {
	if f.signDecided {
		return f.remove
	}
	first, last := byte(0), byte(0)
	for i := 0; i < len(f.letters) && i < len(f.letterSigns); i++ {
		if f.letters[i] != 'i' {
			continue
		}
		if first == 0 {
			first = f.letterSigns[i]
		}
		last = f.letterSigns[i]
	}
	if last == 0 {
		// The letter rode in on a name rather than on a word — `integer +x n`
		// — so there is no `i` to read a sign from and the word's is all
		// there is.
		return f.remove
	}
	return last == '+'
}

// applyAttributes records what a name has been declared to be.
func (r *Runner) applyAttributes(name string, f declareFlags) {
	r.applyAttributesOver(name, f, nil)
}

// applyAttributesOver is applyAttributes for an operand that carries a value,
// which a produced parameter the line ends hears first. It reports whether the
// value went to the producer, in which case the name already holds what it
// will hold and the value is not stored again. See
// Runner.producedParameterRetyped.
func (r *Runner) applyAttributesOver(name string, f declareFlags, value *string) bool {
	// The letters a produced parameter carries before this line moves them,
	// for the reading it gives up if the line ends it. See
	// Runner.producedParameterRetyped.
	before := r.producedLettersBefore(name, f)
	r.applyLetters(name, f)
	return r.producedParameterRetyped(name, before, value)
}

// applyLetters is applyAttributes without the produced parameter's half.
func (r *Runner) applyLetters(name string, f declareFlags) {
	// What the name was before this line's numeric letters land, which the
	// case letters below ask. See caseLettersKeptApart.
	_, floatBefore := r.floatPrecision[name]
	numericBefore := r.attrHas(name, attrInteger) || floatBefore
	defer r.noteAFloatLetterArriving(name, floatBefore)
	if f.integer {
		r.applyIntegerLetter(name, f, floatBefore)
	}
	if f.widthLetter != 0 {
		r.applyWidthLetters(name, f)
	}
	if f.float && r.applyFloatLetter(name, f) {
		return
	}
	if f.export {
		// A plus word takes the attribute off — unless the *name the command
		// was called by* is what asked for it, which no plus on some other
		// letter may cancel. The same reading `integer` takes for its own
		// type letter: measured 2026-09-12, `export +i q=4` still exports in
		// the shell whose `export` reads the declaration letters, and lists
		// as `export q=4`. See exportForced.
		//
		// **The letter's own sign, not the last word's.** `typeset +x -i e`
		// unexports `e` in bash 5.3, zsh 5.9.2 and ksh93 alike, measured
		// 2026-10-02 — the `-i` word after it does not turn the `+x` into a
		// request to export. Reading the word's sign exported a name the
		// line was taking the attribute off.
		// Unless the builtin's name settled the sign for the whole line,
		// which is `integer`'s axis: see signDecided.
		on := !f.letterOff('x')
		r.declarationExports(name, on || f.exportForced)
	}
	// The case attributes fold at assignment here, which is what bash and
	// ksh93 do. zsh stores the raw text and folds on *expansion* — every
	// read agrees with the other two, and only its `typeset -p` betrays the
	// difference by listing the raw value. That listing nuance is
	// deliberately not modeled; the fold every script observes is.
	// A numeric letter on the *same* declaration does not take the value out
	// of the case attribute's hands — `typeset -li i=3+4` is `7` and
	// `typeset -li v=AB` is `0` on ksh93u+, bash 5.3.15 and zsh 5.9.2 alike,
	// in either order of the two letters — but it does not take the
	// *attribute* off either, which is what this used to read it as.
	// Measured 2026-09-12, `typeset -li v=4` lists `typeset -il v=4` in zsh,
	// `declare -il v="4"` in bash and `typeset -l -i v=4` in ksh93, where
	// this shell listed a bare `typeset -i v=4` in all three (#2541). So the
	// letter is recorded and only the two questions below are asked of the
	// dialect.
	//
	// Not the same question as CaseAttributeReplacesTheNumericAttribute,
	// which is about a *later* declaration and where the three disagree:
	// `typeset -i i; typeset -l i` leaves `3+4` in ksh93 and `7` in the
	// other two. One command is not two, and this shell was reading the
	// axis for both — so `integer='typeset -li'`, this shell's own alias
	// for its own builtin, stopped evaluating anything (#2345). That is why
	// caseLetterReplacesTheNumeric is still asked only where no numeric
	// letter shares the line.
	numeric := f.integer || f.float
	canceled := r.caseLettersCancel(name, f)
	if !canceled && r.caseListingMayPart(name, f, numeric || numericBefore) &&
		r.ask(r.sem().CaseListingAndFoldAreSeparate,
			"a case letter's listing and its fold being two pieces of state") {
		r.caseLettersKeptApart(name, f, numeric, numericBefore)
		f.lower, f.upper = false, false
	}
	if r.unspecified {
		return
	}
	if !canceled {
		r.applyCaseLetters(name, f, numeric)
	}
	r.applyFlagLetters(name, f)
}

// applyIntegerLetter is applyLetters for the integer letter and its base.
func (r *Runner) applyIntegerLetter(name string, f declareFlags, floatBefore bool) {
	if f.integerComesOff() && !f.integerForced {
		r.attrClear(name, attrInteger)
		// The base goes with the attribute — measured, `typeset +i j`
		// leaves the text the name is holding alone and a *later* `j=3`
		// is plain, so what the plus form takes off is the rendering of
		// what comes next and not what is already there.
		delete(r.integerBase, name)
	} else {
		r.attrSet(name, attrInteger)
		// See the float branch below: the later declaration speaks, and
		// `typeset -F 3 x=1.5; typeset -i x` reads `1`.
		if floatBefore && r.localInTheInnermostScope(name) {
			// A local the script had made a float, retyped: the letter
			// owns the base as it does on a fresh local. See
			// Runner.localIntegerLetterOwnsTheBase.
			r.localIntegerLetterOwnsTheBase(name, f)
		}
		delete(r.floatPrecision, name)
		r.markFloatExponent(name, false)
		r.numericLetterReplacesTheCase(name)
		switch {
		case f.baseNamed && f.base == 10 && r.integerBaseTenIsNone():
			// Ten written down where ten is the letter's default
			// records nothing at all, so a name that had a base loses
			// it: measured, `typeset -i16 h=255; typeset -i10 h` reads
			// `255` in ksh93 and lists back without a base word.
			delete(r.integerBase, name)
			r.rerenderInTheNewBase(name)
		case f.baseNamed && f.base == 0:
			// Zero is not a base and is not "no base" either: it leaves
			// the one the name already has exactly where it is.
			// Measured 2026-09-12 on ksh93u+, `typeset -i16 e=255;
			// typeset -i0 e` still reads `16#ff` — where the same line
			// with `-i1` reads `255`, which is the row that says the two
			// are not one rule.
		case f.baseNamed && f.base < 2:
			// Anything else below two records nothing, so a name that
			// had a base loses it and one that had none never gets one:
			// `typeset -i1 b=5` lists as `typeset -i b=5` and
			// `typeset -i-5 j=100` does too. Same shape as the ten
			// branch above, and reached for the same reason — this is
			// the base that is not written down.
			delete(r.integerBase, name)
			r.rerenderInTheNewBase(name)
		case f.baseNamed:
			r.setIntegerBase(name, f.base)
			// The base applies to what the name already holds, not only
			// to what is written next: measured, `typeset -i i=5;
			// typeset -i16 i` reads back `16#5`, and `typeset -i16
			// h=255; typeset -i8 h` re-renders to `8#377`. A declaration
			// that also assigns stores its value after this runs, so the
			// one line covers both spellings — the same shape `-U` has
			// just below.
			r.rerenderInTheNewBase(name)
		case r.integerBaseNamed(name) != 0 && r.integerBaseTenIsNone():
			// The letter with no base is the letter naming ten, where
			// ten is what it names by default — so it takes the base off
			// a name that had one and re-renders what is standing there:
			// measured, `typeset -i16 a=255; typeset -i a` is `255` in
			// ksh93 and `16#FF` in zsh, and `integer a` is the same
			// declaration under another word. Another letter is not this
			// question: `typeset -x` over a based name leaves the base
			// alone in both, which is why nothing is asked unless the
			// integer letter itself was written.
			delete(r.integerBase, name)
			r.rerenderInTheNewBase(name)
		}
	}
}

// applyWidthLetters is applyLetters for the width letters, `L`, `R` and `Z`.
func (r *Runner) applyWidthLetters(name string, f declareFlags) {
	if f.lettersOff("LRZ") {
		switch {
		case r.widthLettersAreSeparable():
			// Where the letters are two attributes rather than one, a
			// plus form takes off the one it **names** and leaves the
			// rest standing — see widthLettersTakenOff, where the rows
			// are (#4828).
			r.widthLettersTakenOff(name, widthLettersRemoved(f))
		case r.sem().DeclareZeroFillLetter == DeclareZeroFillLetterRidesOnTheJustification:
			// And where the fill rides on a justification the letters are
			// still not one attribute: they are three, and each plus
			// form clears the ones its letter writes — see
			// widthLettersTakenOffRiding, where the rows are (#4841).
			r.widthLettersTakenOffRiding(name, widthLettersRemoved(f))
		default:
			// `typeset +L e` takes the attribute off and reveals the text
			// the name was holding all along — measured, `typeset -L 3
			// e=abcd; typeset +L e` reads `abcd` and lists as a plain
			// `typeset e=abcd`. Nothing is written back, exactly as
			// `+F` and `+i` write nothing back, because this shell
			// never stored the padded text in the first place.
			//
			// A zero fill is the one part of a presentation that does
			// come back off, in the column that stored one — see
			// widthZerosUnwound, where the measurement is. The other
			// column's plus form was measured at the same time and is
			// neither of these: `typeset -L5 a=7; typeset +Z a` leaves
			// the `L` standing there where this takes the whole
			// attribute off. Left as found, and filed.
			r.widthZerosUnwound(name)
			delete(r.fieldWidth, name)
		}
	} else {
		// The attribute being replaced presented the text the name is
		// holding, and the one arriving has to read the text rather than
		// the presentation — see widthUnwound, where the measurements
		// are.
		r.widthUnwound(name)
		if r.fieldWidth == nil {
			r.fieldWidth = map[string]fieldWidth{}
		}
		had, hadOne := r.fieldWidth[name]
		w := r.widthArriving(f, had, hadOne)
		if n, named := r.declaredWidthNumber(f); named {
			// A number written down replaces whatever the name had,
			// including a width it had learned: measured, `typeset -L 3
			// f=abcd; typeset -R 4 f` lists as `typeset -R4 f=abcd`. A
			// written zero names no width and leaves the learning to
			// the value, which is the branch widthLearned takes.
			w.width = n
		}
		r.fieldWidth[name] = w
		// The three letters and the float one are not exclusive in the
		// panel — `typeset -lL 4 d=ABCD` is `abcd`, both letters acting
		// — so nothing is taken off here. The integer letter is the one
		// that swallows the number instead of sharing it, and the parse
		// has already settled that: `typeset -iL 3 k=12345` reads the 3
		// as a *base* in zsh and lists `typeset -i3`.
	}
}

// applyFloatLetter is applyLetters for the float letters, `E` and `F`. True is
// an unspecified question raised on the way, which ends the declaration's
// letters there.
func (r *Runner) applyFloatLetter(name string, f declareFlags) bool {
	if f.lettersOff("EF") {
		// `typeset +F x` takes the attribute off and leaves the text the
		// name is holding alone: measured, `typeset -F 3 x=1.5; typeset
		// +F x` reads `1.500` still and lists as a plain `typeset
		// x=1.500`. What the plus form takes off is the rendering of
		// what comes next, the same as `+i`.
		delete(r.floatPrecision, name)
		// And the letter beside it, which is the format rather than the
		// places: `typeset +E x` leaves a plain name and not one that
		// renders as `F`.
		r.markFloatExponent(name, false)
	} else {
		if r.floatPrecision == nil {
			r.floatPrecision = map[string]int{}
		}
		if _, had := r.floatPrecision[name]; !had {
			// The attribute *arriving* at a name that did not carry it:
			// whatever the name is holding is characters, and the number
			// behind them can only be read out of those characters.
			// Measured, `typeset -F1 f=3.14159265358979; typeset +F f;
			// typeset -F1 f` reads `3.1000000000000001` from `$(( f ))`
			// in zsh 5.9.2 — the plus form leaves a scalar, and every
			// digit past the rendering is gone with it.
			//
			// The one place any of that is said, because every route
			// that takes the attribute off — `+F`, `-i` over it, a case
			// letter, `unset`, a shadow — has to pass through here
			// before the number can be read again. See
			// interp/floatformat.go.
			r.forgetStoredFloat(name)
		}
		// Which of the two letters declared it. Written whichever way
		// round, so `typeset -E 3 x; typeset -F 3 x` really is the plain
		// rendering afterwards and the attribute is not half of each.
		r.markFloatExponent(name, f.floatExponent)
		// A bare `-F` or `-E` over a name that already has a precision
		// keeps it in one shell and resets it to the letter's default in
		// the other — measured, `typeset -F 3 x=1.5; typeset -F x` is
		// `1.500` in zsh 5.9.2 and `typeset -E 3 a=1.23456789; typeset
		// -E a` reads `1.23` and then `1.23456789` in ksh93u+. That was
		// a note here while zsh was the only dialect given the attribute
		// and is Semantics.BareFloatLetterResetsThePrecision since
		// ksh93 gained the `E` letter (#2559).
		if f.precisionNamed || r.floatPrecision[name] == 0 ||
			r.ask(r.sem().BareFloatLetterResetsThePrecision,
				"a bare float letter resetting a precision the name already had") {
			r.floatPrecision[name] = f.precision
		}
		if r.unspecified {
			return true
		}
		// The two attributes cannot both stand and the later
		// *declaration* speaks: measured, `typeset -i x=5; typeset -F 3
		// x` reads `5.000` and the reverse reads `1`. Within one word it
		// is the earlier letter, which the parse settled.
		r.attrClear(name, attrInteger)
		delete(r.integerBase, name)
		// The precision applies to what the name already holds and not
		// only to what is written next — `v=1.5; typeset -F 3 v` is
		// `1.500` and `typeset -i16 v=255; typeset -F 3 v` is `255.000`
		// — but nothing is written back here. That is
		// rereadStandingValue's job, which declareEmpty reaches once
		// these attributes are recorded, and going through it rather
		// than around it is what makes the re-read meet
		// AttributeRereadsTheValueItFinds and evaluate through the
		// arithmetic. A re-render of its own read the standing text with
		// strconv, which left `16#FF` exactly where it was.
		r.numericLetterReplacesTheCase(name)
	}
	return false
}

// applyCaseLetters is applyLetters for the case letters, `l`, `u` and `c`, on
// a line where they do not cancel each other.
func (r *Runner) applyCaseLetters(name string, f declareFlags, numeric bool) {
	if f.lower {
		if f.letterOff('l') {
			r.attrClear(name, attrLower)
		} else {
			r.attrSet(name, attrLower)
			delete(r.capitalized, name)
			// The case attributes cannot both stand: the later one
			// speaks, which is what both shells measured do.
			r.attrClear(name, attrUpper)
			if !numeric {
				r.caseLetterReplacesTheNumeric(name)
			}
		}
	}
	upperRecords := f.upper
	if upperRecords && numeric {
		// One shell writes nothing down for the upper letter beside a
		// numeric type letter, where it writes the lower one down. Asked
		// only here, so a line with no numeric letter on it meets no
		// question — see upperLetterRecordsNothing.
		upperRecords = !r.upperLetterRecordsNothing()
	}
	if upperRecords {
		if f.letterOff('u') {
			r.attrClear(name, attrUpper)
		} else {
			r.attrSet(name, attrUpper)
			r.attrClear(name, attrLower)
			delete(r.capitalized, name)
			if !numeric {
				r.caseLetterReplacesTheNumeric(name)
			}
		}
	}
	if f.capital {
		if r.capitalized == nil {
			r.capitalized = map[string]bool{}
		}
		if f.letterOff('c') {
			delete(r.capitalized, name)
		} else {
			r.capitalized[name] = true
			// The three case attributes cannot stand together: the later one
			// speaks, the same rule the other two already follow.
			r.attrClear(name, attrLower)
			r.attrClear(name, attrUpper)
			if !numeric {
				r.caseLetterReplacesTheNumeric(name)
			}
		}
	}
}

// applyFlagLetters is applyLetters for the letters that only set a flag on the
// name: `U`, `t` and `H`.
func (r *Runner) applyFlagLetters(name string, f declareFlags) {
	if f.unique {
		if f.letterOff('U') {
			// `+U` drops the attribute and leaves the elements that are
			// there alone: measured, `typeset -U c=(1 2 3 2)` is `1 2 3`,
			// and `typeset +U c; c+=(1)` is `1 2 3 1` — the duplicate the
			// append brought stands.
			r.attrClear(name, attrUnique)
		} else {
			r.attrSet(name, attrUnique)
			// The attribute applies to what the name already holds, not
			// only to what is written next: measured, `b=(1 1 2)` followed
			// by `typeset -U b` reads back `1 2`. A declaration that also
			// assigns has already stored its value by the time this runs,
			// so this one line covers both spellings.
			if a, ok := r.arraysLookup(name); ok {
				r.storeArray(name, a)
			}
			// And the scalar half of a tie, whose value is the fields a
			// separator names rather than elements in that table: the same
			// re-read, on the side the line above cannot see. This is the
			// half #4495 was missing — the `-T` a line earlier is what had
			// assigned the value the letter then had nothing to say about.
			r.uniquifyTiedScalar(name)
		}
	}
	if f.traced {
		if f.letterOff('t') {
			// `+t` takes the letter off and leaves everything else standing:
			// measured on all three shells with the attribute, `typeset -t
			// T=1` then `typeset +t T` lists the plain form with the value
			// still there.
			r.attrClear(name, attrTraced)
		} else {
			r.attrSet(name, attrTraced)
		}
	}
	if f.hidden {
		if f.letterOff('H') {
			// `+H` takes the value back out of hiding and leaves everything
			// else alone: measured, `typeset -iH n=5` lists as `typeset -i n`
			// and `typeset +H n` lists as `typeset -i n=5`.
			r.attrClear(name, attrHidden)
		} else {
			r.attrSet(name, attrHidden)
		}
	}
}

// producedLetters is the type letters a produced parameter carried before a
// declaration moved them, and whether there is anything to settle at all.
type producedLetters struct {
	watch    bool
	integer  bool
	base     int
	float    bool
	prec     int
	exponent bool
}

// producedLettersBefore takes the snapshot producedParameterRetyped reads the
// parameter's last value through, for a line that writes a type letter over
// a produced name. A line that writes none — `typeset -x SECONDS`, `typeset
// -r RANDOM` — moves nothing and is not watched.
func (r *Runner) producedLettersBefore(name string, f declareFlags) producedLetters {
	if !f.integer && !f.float && !f.lower && !f.upper && !f.capital {
		return producedLetters{}
	}
	if _, ok := r.producedDeclaration(name); !ok || !r.DynamicParameter(name) {
		return producedLetters{}
	}
	prec, float := r.floatPrecision[name]
	return producedLetters{
		watch: true, integer: r.attrHas(name, attrInteger), base: r.integerBase[name],
		float: float, prec: prec, exponent: r.floatIsExponent(name),
	}
}

// producedParameterRetyped ends a producer whose parameter a declaration has
// just given a type letter other than the stated one, in the dialect that
// does that, leaving the name holding the reading it gave at that moment
// through the new letters. See Semantics.RetypingEndsAProducedParameter.
//
// By letter and not by kind, because that is where the measurement draws the
// line: `-F 5` over the stated `-F 3` keeps SECONDS counting and `-E` of any
// precision stops it, both being floats. Asked only once a letter has moved,
// so a dialect's own `typeset -F 3 SECONDS` opener and every `typeset -i16
// RANDOM` meet no question.
//
// The reading is taken through the letters the name carried *before* the
// line, which is what the shell was showing a moment ago: `typeset -E 2
// SECONDS` lists `typeset -E 2 SECONDS=0`, the stated three-place `0.000`
// read as a number and written in the new format, and not the clock's raw
// fraction in that format.
//
// A value on the same operand is heard by the producer first, as an
// assignment would be, and the reading is taken after it — so the value
// seeds or sets and is not what the name ends up holding. Measured
// 2026-12-26 on ksh93u+ 2012-08-01 under `-c` (#7810):
//
//	typeset -F RANDOM=100; echo $RANDOM $RANDOM   13479.0000000000 twice
//	typeset -E RANDOM=100; echo $RANDOM $RANDOM   13479 13479
//	typeset -u RANDOM=100; echo $RANDOM $RANDOM   13479 13479
//	typeset -F RANDOM; RANDOM=100; echo $RANDOM   100.0000000000
//
// 13479 being the first draw after `RANDOM=100`. The later assignment on
// the last row reaches an ordinary float, since the declaration before it
// had already ended the producer. It reports whether the value was taken.
func (r *Runner) producedParameterRetyped(name string, before producedLetters, value *string) bool {
	if !before.watch || r.unspecified {
		return false
	}
	pd, ok := r.producedDeclaration(name)
	if !ok || !r.DynamicParameter(name) {
		return false
	}
	if r.producedLetterStands(name, pd) {
		return false
	}
	if !r.ask(r.sem().RetypingEndsAProducedParameter,
		"a declaration of another type ending a produced parameter") {
		return false
	}
	produce, ok := r.producersLookup(name)
	if !ok {
		return false
	}
	reading := r.withProducedLetters(name, before, func() string {
		if value != nil {
			r.setVarAs(name, *value, assignedByDeclaration)
		}
		return produce(r)
	})
	r.producersDel(name)
	delete(r.dynamicWriters, name)
	delete(r.assigned, name)
	delete(r.dynamicDeclarations, name)
	if r.endedProducers == nil {
		r.endedProducers = map[string]bool{}
	}
	r.endedProducers[name] = true
	if folded, ok := r.attributeFolded(name, reading); ok {
		r.varsPut(name, folded)
	}
	return value != nil
}

// withProducedLetters runs read with the name's type letters put back the way
// the snapshot holds them, and the line's own letters back on afterwards.
func (r *Runner) withProducedLetters(name string, before producedLetters, read func() string) string {
	prec, float := r.floatPrecision[name]
	integer, base, exponent := r.attrHas(name, attrInteger), r.integerBaseNamed(name), r.floatIsExponent(name)
	put := func(p producedLetters) {
		if p.float {
			if r.floatPrecision == nil {
				r.floatPrecision = map[string]int{}
			}
			r.floatPrecision[name] = p.prec
		} else {
			delete(r.floatPrecision, name)
		}
		r.markFloatExponent(name, p.exponent)
		if p.integer {
			r.attrSet(name, attrInteger)
		} else {
			r.attrClear(name, attrInteger)
		}
		if p.base != 0 {
			r.setIntegerBase(name, p.base)
		} else {
			delete(r.integerBase, name)
		}
	}
	put(before)
	v := read()
	put(producedLetters{integer: integer, base: base, float: float, prec: prec, exponent: exponent})
	return v
}

// producedLetterStands reports whether the type letter the dialect states
// for a produced parameter is the one the name carries now: the integer
// letter, in any base, or the fixed-point float letter, at any precision.
// A stated shape with neither letter has nothing to lose.
func (r *Runner) producedLetterStands(name string, pd ProducedDeclaration) bool {
	_, float := r.floatPrecision[name]
	switch {
	case pd.Integer:
		return r.attrHas(name, attrInteger)
	case pd.Float:
		return float && !r.floatIsExponent(name)
	}
	return true
}

// namesANumericType reports whether this declaration actually *adds* the
// integer or the float attribute, as against writing the letter under a plus
// or not writing one at all.
//
// Two readers and they ask it for opposite reasons — inconsistentTypeRefused,
// where naming a type is what makes a declaration something other than a plain
// word over a compound cell, and numericTypeLetterRetypesFrozen, where it is
// the first half of a retype. One function so the two cannot come apart, which
// is the failure a second copy of `f.integer && !f.integerComesOff()` invites.
func (f declareFlags) namesANumericType() bool {
	switch {
	case f.integer:
		return !f.integerComesOff()
	case f.float:
		return !f.lettersOff("EF")
	}
	return false
}

// noteALetterMakingAFrozenScalarAContainer records, just before this line's
// letters land, that an `-a` or `-A` letter is about to make a frozen scalar
// a container on an operand whose value is an array literal — so that the
// literal, stored after the builtin by assignOperands, is not refused for the
// container its own letter made. See Runner.frozenScalarRetyped (#6514).
//
// Called by every declaration route that applies letters, `typeset` and
// `local` alike, so that one of them does not keep the refusal the other
// lost.
func (r *Runner) noteALetterMakingAFrozenScalarAContainer(name string, f declareFlags) {
	if !f.array && !f.assoc || !r.literalOperands[name] ||
		!r.attrHas(name, attrReadonly) || r.nameIsAnArray(name) {
		return
	}
	if r.containerByThisLinesLetter == nil {
		r.containerByThisLinesLetter = map[string]bool{}
	}
	r.containerByThisLinesLetter[name] = true
}

// numericTypeLetterRetypesFrozen reports whether this operand is the second
// shape a frozen name still takes: a declaration whose integer or float letter
// gives the name a numeric type it does not already hold.
//
// The letter half of what frozenScalarRetyped answers for an array literal,
// and its own question rather than the same one reached twice — the two have
// different domains over the same frozen name. A frozen *array* is retyped by
// the letter and is not retyped by the literal, measured 2026-09-12 on zsh
// 5.9.2: `typeset -ar q=(a); typeset -gi q=4` lists `typeset -ir q=4` where
// `readonly q=(a); typeset -g q=(b)` is `read-only variable: q`. See
// Semantics.NumericTypeLetterRetypesAFrozenName for the whole panel.
//
// Four guards before the dialect is reached, and each is a measured
// discriminator:
//
//   - the name is frozen, or there was nothing to be exempt from;
//   - a numeric type letter is actually being *added*, so `typeset +i` and a
//     line with no type letter at all keep the refusal they had;
//   - the type is one the name does not already hold, which is the *retype*
//     half — `typeset -ir q=1; typeset -gi q=4` is refused, and so is the same
//     line with a base written on it, because a base is not a type;
//   - the name is not a module's absent parameter, whose kind this shell does
//     not know. The same guard frozenScalarRetyped carries, for the same
//     measured reason.
//
// The integer and float attributes are the two this engine records, so they
// are the two asked about. `-E` is the float attribute wearing a second
// rendering — measured, `typeset -Fr q=1; typeset -gE q=4` is refused in zsh,
// which says the two letters name one type — and it is not implemented here
// yet, so no third branch would have anything to read.
// namesAValueShapingAttribute reports whether this declaration writes a letter
// that says what the name's values *are* or what kind of cell holds them.
//
// The same list clearTypeAttributes takes off — the integer and float letters,
// the two case letters and a field width — plus the two array letters, which
// say the kind rather than the type. Every one of them changes what a read of
// the name produces or what a write to it means, which is the distinction the
// panel draws: `-x`, `-t`, `-r` and `-g` are permissions and placement and are
// deliberately outside it. See Semantics.AttributeOverAFrozenNameIsRefused for
// where the line was measured.
//
// The **sign is not read**, and that is measured rather than convenient:
// bash 5.3 refuses `typeset +i q` over a frozen `-i` name exactly as it
// refuses `typeset -i q`, so what the refusal is about is the letter being
// written at all. A helper that asked namesANumericType here would answer No
// for the plus form and let it through, which is the second-helper shape this
// tree keeps rediscovering.
func (f declareFlags) namesAValueShapingAttribute() bool {
	return f.integer || f.float || f.widthLetter != 0 ||
		f.lower || f.upper || f.capital || f.array || f.assoc
}

// namesAValueBearingType is the narrower list one dialect refuses over a
// frozen name that holds **nothing**: the letters that say what a value of
// this name *is*, so that declaring one over a name with no value would have
// to invent the value — an integer zero, a float, a padded field, a compound
// with no members.
//
// Three of namesAValueShapingAttribute's letters are deliberately not here,
// and they are the discriminator rather than an omission: the two case
// letters and the two array letters are taken over the same frozen name in
// that shell, with a value and without. A case letter folds a value that is
// not there yet and an array letter makes the name a container rather than
// giving it one. The compound letter is here because it was measured here.
// See Semantics.TypeLetterOverAFrozenNameWithNoValueIsRefused for the table.
func (f declareFlags) namesAValueBearingType() bool {
	return f.integer || f.float || f.widthLetter != 0 || f.compoundVar
}

// namesAKeyedCell is the other narrow list that one dialect refuses over a
// frozen name, and it is the complement of the one above in both halves: the
// letters that make the name a cell addressed **by name** rather than by
// number, refused where the frozen name *holds* something.
//
// The indexed array letter is deliberately not here and is the
// discriminator: `c=1; readonly c; typeset -a c` is taken in that shell,
// where the two beside it are refused. An indexed array can keep a scalar as
// element zero and a keyed one cannot, which is the shape the measurement
// draws. See Semantics.KeyedLetterOverAFrozenNameHoldingAValueIsRefused.
func (f declareFlags) namesAKeyedCell() bool {
	return f.assoc || f.compoundVar
}

// attributeOverFrozenRefused reports whether this operand is refused for
// naming an attribute over a frozen name, having said so.
//
// It stands in front of applyAttributes and not inside the store, which is the
// ordering #1673 deliberately chose against for the *value* — `declare -r c=1`
// has to set `c` and then freeze it, so applying the attributes up front made
// a declaration refuse its own value. This is a third branch rather than a
// move of that one: the name is frozen *before* this line runs, so nothing on
// this line can be the thing that froze it.
//
// Two guards before the dialect is reached, and both are measured:
//
//   - the name is frozen, or there is nothing to refuse;
//   - a value-shaping letter is written, since the panel takes `-x`, `-t`,
//     `-r`, `-g` and a bare word over a frozen name in every column.
//
// numericTypeLetterRetypesFrozen is asked by the caller first and takes its
// own names out, so a dialect that exempts a retype never arrives here.
//
// **Three axes and not one**, because one dialect's answer is not a constant:
// it turns on what the frozen name holds, and it turns the *opposite* way for
// two different sets of letters.
//
//   - The wide one is asked first and is what bash answers yes to. It covers
//     every value-shaping letter over any frozen name, assigning operand
//     included, which is the shape #2561 is about.
//   - Where that says no, a frozen name **holding nothing** still refuses the
//     letters a value has to be built for — see
//     Semantics.TypeLetterOverAFrozenNameWithNoValueIsRefused (#3937).
//   - And a frozen name **holding something** still refuses the letters whose
//     cell cannot hold what is there — see
//     Semantics.KeyedLetterOverAFrozenNameHoldingAValueIsRefused (#3965).
//
// The last two are complements and cannot both fire, which is what the one
// `holds` below says out loud. Both are worded as an attribute's refusal
// rather than as an assignment's, which is what the form says; the wide one
// keeps the declaration's wording it was measured with.
//
// Both narrow ones are the **valueless operand** only, and `assigns` is what
// says so. An operand carrying a value is decided at the store: measured
// 2026-09-20, `readonly c; typeset -i c=4` is the plain assignment refusal
// there, and `readonly c; typeset -C c=(a=1)` is **taken**, which is the rule
// #3915 records. Refusing here would take that one back.
func (r *Runner) attributeOverFrozenRefused(name string, f declareFlags, assigns bool) bool {
	if !r.attrHas(name, attrReadonly) {
		return false
	}
	if f.namesAValueShapingAttribute() || f.nameref {
		// **The reference letter is here too**, and it is not a value shape:
		// what it changes is where the name's reads and writes land, which a
		// frozen name has even more reason to refuse than a letter about the
		// value's type. Measured 2026-09-23 against bash 5.3.15 in the pinned
		// image and bash 5.3.20 on macOS: with `declare -r A=x` already
		// standing, `declare -n A`, `declare -n A=y` and `declare -nr A=x`
		// are all `declare: A: readonly variable` at 1, where this shell took
		// all three at 0 and redirected a name the script had frozen.
		// ksh93u+ refuses the same shape in its own words.
		//
		// The controls, which are what say it is the letter and not the
		// declaration: `declare -r A` over the same name is 0 in both, `+n`
		// over it is 0 in both, and `-n` over a name nothing has frozen is 0.
		// The `local -n` form already refused it — that path asks this same
		// gate one operand loop over, which is what made the gap visible.
		//
		// Under the on sign alone: f.nameref is false for `+n`, which the
		// third control covers.
		wide := r.sem().AttributeOverAFrozenNameIsRefused
		if r.ask(wide, "an attribute letter over a frozen name being refused") {
			if r.unspecified {
				return true
			}
			return r.refuseReadonly(name, assignedByDeclaration)
		}
		if wide == Unspecified {
			// It has just reported itself unanswered, and asking the
			// narrower question would complain twice about one declaration.
			return false
		}
	}
	if assigns || r.literalOperands[name] {
		// The operand carries a value, so the store decides it. Both halves
		// of that question, because an array or compound literal is not a
		// `name=value` word: `typeset -C c=(a=1)` reaches the loop as the
		// bare name with the parentheses held aside, so `assigns` alone
		// would read it as carrying nothing — the same pair
		// compoundKindChanged reads, for the same reason.
		return false
	}
	var axis Answer
	var why string
	switch holds := r.nameHoldsSomething(name); {
	case !holds && f.namesAValueBearingType():
		axis = r.sem().TypeLetterOverAFrozenNameWithNoValueIsRefused
		why = "a type letter over a frozen name that holds nothing being refused"
	case holds && f.namesAKeyedCell():
		axis = r.sem().KeyedLetterOverAFrozenNameHoldingAValueIsRefused
		why = "a keyed-cell letter over a frozen name that holds a value being refused"
	default:
		return false
	}
	if !r.ask(axis, why) {
		return false
	}
	if r.unspecified {
		return true
	}
	return r.refuseReadonly(name, attributeRatherThanAValue)
}

func (r *Runner) numericTypeLetterRetypesFrozen(name string, f declareFlags) bool {
	if !r.attrHas(name, attrReadonly) {
		return false
	}
	if !f.namesANumericType() {
		return false
	}
	switch {
	case f.integer && r.attrHas(name, attrInteger):
		// Already an integer, so nothing is being retyped and the ordinary
		// refusal stands.
		return false
	case f.float:
		if _, isFloat := r.floatPrecision[name]; isFloat {
			return false
		}
	}
	if r.AbsentParameter(name) {
		return false
	}
	return r.ask(r.sem().NumericTypeLetterRetypesAFrozenName,
		"a numeric type letter retyping a frozen name")
}

// The listing record's bits — see Runner.caseListing.
const (
	caseListsLower byte = 1 << iota
	caseListsUpper
	// caseListingRecorded marks a record as present, so a name whose
	// listing writes neither letter is told apart from one with no record.
	caseListingRecorded
)

// caseLettersKeptApart is a line writing `l` or `u`, in the dialect that keeps
// the case letters' **listing** and their **fold** as two pieces of state. The
// fold stays in attrLower and attrUpper, where every store reads it;
// the listing is Runner.caseListing. See Semantics.CaseListingAndFoldAreSeparate,
// where the rows are (#5671).
//
// numericLine is a numeric letter written on this line under either sign, and
// numericBefore a numeric attribute the name carried coming in: under either,
// `l` and `u` are long and unsigned, and touch only the listing.
func (r *Runner) caseLettersKeptApart(name string, f declareFlags, numericLine, numericBefore bool) {
	rec := r.caseListing[name]
	if rec == 0 {
		// A name that took its fold some other way lists by it.
		switch {
		case r.attrHas(name, attrLower):
			rec = caseListsLower
		case r.attrHas(name, attrUpper):
			rec = caseListsUpper
		}
	}
	bits := rec &^ caseListingRecorded
	foldBefore := r.attrHas(name, attrLower) || r.attrHas(name, attrUpper)
	letters := byte(0)
	if f.lower {
		letters |= caseListsLower
	}
	if f.upper {
		letters |= caseListsUpper
	}
	numeric := numericLine || numericBefore
	if f.remove {
		// A plus letter clears its own listing letter and takes the fold off,
		// whichever letter the fold was: `typeset -l s=Bc; typeset +u s`
		// still lists `-l` and folds nothing.
		r.setCaseListing(name, (bits&^letters)|caseListingRecorded)
		if !numeric {
			r.attrClear(name, attrLower)
			r.attrClear(name, attrUpper)
		}
		return
	}
	// A minus line lists the letters it writes and no others; both of them
	// list as neither.
	r.setCaseListing(name, letters|caseListingRecorded)
	if numeric {
		if numericBefore && !numericLine {
			// The letter still takes the number off, and folds nothing:
			// `typeset -i s=1; typeset -l s` lists `typeset -l s=1`, and a
			// later `s=Qz` stays `Qz`.
			r.caseLetterReplacesTheNumeric(name)
		}
		return
	}
	// The fold is the later of the letters written.
	later := caseListsUpper
	if strings.LastIndexByte(f.letters, 'l') > strings.LastIndexByte(f.letters, 'u') ||
		!f.upper {
		later = caseListsLower
	}
	if later == caseListsLower {
		r.attrSet(name, attrLower)
		r.attrClear(name, attrUpper)
	} else {
		r.attrSet(name, attrUpper)
		r.attrClear(name, attrLower)
	}
	delete(r.capitalized, name)
	r.caseLetterReplacesTheNumeric(name)
	// And two lines on which the fold reaches no value. A valueless letter
	// whose listing letter the name already had re-reads nothing: `typeset
	// -l s=Bc; typeset +u s; s=XY; typeset -l s` holds `XY`. An `x` beside the
	// letter over a name that folded nothing before stores this line's value
	// and keeps the one it had, unfolded: `typeset -lx s=Bc` holds `Bc`,
	// where `typeset -u s=Ab; typeset -lx s=Bc` holds `bc`.
	exporting := f.export && !f.letterOff('x')
	alreadyListed := bits&later != 0 && !r.caseFoldOperandValued
	if r.caseFoldMayBeHeld && (alreadyListed || (exporting && !foldBefore)) {
		r.caseFoldHeld = name
	}
}

// caseListingMayPart reports whether this line is one on which a case
// letter's listing and its fold could come apart, which is where
// Semantics.CaseListingAndFoldAreSeparate is asked: a plus letter, both
// letters, a numeric letter on the line or the name, an `x` beside it, or a
// name already carrying a listing record. A single minus letter over a plain
// name lists and folds alike under either answer.
func (r *Runner) caseListingMayPart(name string, f declareFlags, numeric bool) bool {
	if !f.lower && !f.upper {
		return false
	}
	return f.remove || (f.lower && f.upper) || numeric || f.export ||
		r.caseListing[name] != 0
}

// setCaseListing records a name's listing bits, or with 0 forgets them.
func (r *Runner) setCaseListing(name string, rec byte) {
	if rec == 0 {
		delete(r.caseListing, name)
		return
	}
	if r.caseListing == nil {
		r.caseListing = map[string]byte{}
	}
	r.caseListing[name] = rec
}

// caseListingOf is the case letters a name's listing writes, where a record
// says so. Both bits list as neither.
func (r *Runner) caseListingOf(name string) (lower, upper, recorded bool) {
	rec := r.caseListing[name]
	if rec == 0 {
		return false, false, false
	}
	bits := rec &^ caseListingRecorded
	return bits == caseListsLower, bits == caseListsUpper, true
}

// caseLettersCancel reports whether this declaration wrote **both** case
// letters under a minus, which one reading makes a declaration that records
// neither and takes off whichever the name was already carrying — see
// Semantics.TwoCaseLettersOnOneDeclarationCancel.
//
// The removal happens here rather than in the two branches below, because the
// branches are what the cancel switches *off* and a rule that only declined to
// add would leave a standing attribute where two of the three shells take it
// away.
//
// The sign is read per letter and not off the word, which is measured:
// `typeset +l -u z=Ab` lists `typeset -u z=Ab` in zsh and `declare -u z="AB"`
// in bash, so a letter written under a plus is not one of the two that cancel.
// Same reading `readonlyOff` already takes for the `r` letter.
func (r *Runner) caseLettersCancel(name string, f declareFlags) bool {
	// Three letters rather than two, and any pair of them cancels. `-c` is
	// the third — the one dialect that has it answers `declare -- h` with the
	// value untouched to `declare -cu h="mixed case"`, exactly as it does to
	// `-l` with `-u`, so the letter joins this family rather than standing
	// beside it. Measured 2026-09-23 on GNU bash 5.3.15 (#4160).
	written := 0
	for _, letter := range []rune{'l', 'u', 'c'} {
		if !f.wroteCaseLetter(letter) {
			continue
		}
		plus, ok := f.lastSign(letter)
		if !ok || plus {
			// A letter written under a plus is not one of the pair that
			// cancels, which is measured: `typeset +l -u z=Ab` lists
			// `typeset -u z=Ab` in zsh and `declare -u z="AB"` in bash.
			continue
		}
		written++
	}
	if written < 2 {
		return false
	}
	if !r.ask(r.sem().TwoCaseLettersOnOneDeclarationCancel,
		"two case letters written on one declaration") {
		return false
	}
	r.attrClear(name, attrLower)
	r.attrClear(name, attrUpper)
	delete(r.capitalized, name)
	return true
}

// wroteCaseLetter reports whether the declaration asked for one of the three
// case attributes, read off the flag the letter set rather than off the letter
// run — so a letter the dialect does not have cannot be counted.
func (f declareFlags) wroteCaseLetter(letter rune) bool {
	switch letter {
	case 'l':
		return f.lower
	case 'u':
		return f.upper
	case 'c':
		return f.capital
	}
	return false
}

// upperLetterRecordsNothing reports whether `-u` beside a numeric type letter
// on the same declaration records no attribute, where `-l` beside the same
// letter records one — see
// Semantics.UpperCaseLetterBesideANumericTypeLetterRecordsNothing.
//
// A name is not passed and none is needed: the answer is about the pair of
// letters and not about the cell, and the shell that drops the letter drops it
// for every name.
func (r *Runner) upperLetterRecordsNothing() bool {
	return r.ask(r.sem().UpperCaseLetterBesideANumericTypeLetterRecordsNothing,
		"the upper-case letter written beside a numeric type letter")
}

// numericLetterReplacesTheCase takes a case attribute off a name the integer
// or float letter has just been given, where that letter *replaces* what says
// what the name's values are rather than joining it — see
// Semantics.NumericAttributeReplacesTheCaseAttribute.
//
// Asked only where the name is carrying one, which is the narrowest point the
// two answers differ: a plain `typeset -i n` has no case attribute to lose and
// must meet no question at all.
//
// One function for both letters, called from the integer branch and from the
// float branch, because the two are one family and a second copy is where they
// would come apart.
func (r *Runner) numericLetterReplacesTheCase(name string) {
	// The listing letters go with the number's arrival, whether or not a
	// fold stood: `typeset -ul s=Bc; typeset +l s; typeset -i s=3` lists
	// `typeset -i s=3` (#5671). A line writing a case letter beside the
	// number lists it again after this.
	delete(r.caseListing, name)
	if !r.attrHas(name, attrLower) && !r.attrHas(name, attrUpper) && !r.capitalized[name] {
		return
	}
	if !r.ask(r.sem().NumericAttributeReplacesTheCaseAttribute,
		"a numeric letter taking a case attribute off the name") {
		return
	}
	r.attrClear(name, attrLower)
	r.attrClear(name, attrUpper)
}

// caseLetterReplacesTheNumeric is the other direction, and its own axis
// because one shell answers the two differently — see
// Semantics.CaseAttributeReplacesTheNumericAttribute.
//
// The base goes with the integer letter and the precision with the float one,
// for the reason `+i` and `+F` already have: what a type letter leaves behind
// is the text the name is holding, and only the rendering of what comes next
// is taken away.
func (r *Runner) caseLetterReplacesTheNumeric(name string) {
	// The float attribute is a precision, and zero is one a script may write
	// — `typeset -F 0 x` — so the presence of the key is the question and not
	// the number under it, the same distinction precisionNamed draws.
	_, float := r.floatPrecision[name]
	if !r.attrHas(name, attrInteger) && !float {
		return
	}
	if !r.ask(r.sem().CaseAttributeReplacesTheNumericAttribute,
		"a case letter taking the integer or float attribute off the name") {
		return
	}
	r.attrClear(name, attrInteger)
	delete(r.integerBase, name)
	delete(r.floatPrecision, name)
}

// setGlobalVar assigns to a name's global cell, past any local shadowing it.
//
// In this engine there is one table and a stack of saved outer values, so
// the global cell is either the table itself — no scope saved the name — or
// the copy held by the *oldest* scope that did, which is the value the last
// return will put back. Whether `-g` really reaches past a local is the one
// disagreement here, and it is asked only where a local stands in the way —
// with none, both shells that spell the letter write the global.
func (r *Runner) setGlobalVar(name, value string) {
	for _, sc := range r.scopes {
		if !sc.shadowsValue(name) {
			continue
		}
		if _, _, under := r.shellsOwnCellUnderACallPrefix(name); under {
			// The shell's own cell is an enclosing call's assignment prefix
			// entry, which is outside this scope — the frame was pushed
			// before it — and it is what the *visible* cell holds for the
			// length of this declaration. So the write goes there and this
			// scope's saved copy is a temporary like any other, restored
			// over the global when the call it belongs to returns. See
			// interp/globalunderacallprefix.go, which asked the axis for
			// this name before the line began.
			break
		}
		if !r.ask(r.sem().DeclareGlobalReachesPastALocal, "`declare -g` writing past a local of the same name") {
			if r.unspecified {
				return
			}
			// The visible cell — the local — which is what a plain
			// assignment would have written.
			break
		}
		sc.saveValue(name, value, true)
		if sc.madeRecord(recRemovedBefore) {
			sc.putRecord(recRemovedBefore, name, false)
		}
		return
	}
	r.setVarAs(name, value, assignedByDeclaration)
}

// declarationListing answers a declaration that named nothing to declare,
// which is a listing in both shells that have the word — and *which* listing
// is decided by exactly the letters that decide it under `-m`.
//
// So this is that ladder over the whole table instead of over a pattern's
// matches, walked with the same helpers rather than with a second copy of
// them: see declarationNameListing and declarationFilteredNameListing, which
// declareMatching reaches through matchedListing and matchedNameListing. The
// `-m` half was built first (#1696) and the letters were read only there, so
// every one of these rows wrote nothing at all until now — `typeset +` and
// `typeset +x` were silent where the same letters with a `*` pattern
// answered (#1576).
//
// Measured 2026-09-10 on zsh 5.9.2, `-f` with no startup files and a scrubbed
// environment, against a table holding a scalar, an export, an integer, a
// read-only, an array, an association, a unique array and a case-folded pair:
//
//	typeset      every name, its attribute words and its value
//	typeset -    the same: a sign carrying no letters adds nothing
//	typeset +    every name and its attribute words, and no value
//	typeset +x   the exported names alone, and no attribute words
//	typeset +xi  the exported names *and* the integer ones — either letter
//	typeset +g   every name and its value again
//
// `+g` is the row that says the fallback is the bare listing rather than
// silence: `-g` says where a declaration lands rather than what a name
// carries, so there is nothing for it to filter on and the letter drops out.
// `+gx` writes what `+x` writes, which is the same fact from the other side.
//
// The minus sign carrying an attribute letter is the *valued* half of the
// same ladder, measured on the same day and in the same shells:
//
//	typeset -x   the exported names, each with its value
//	typeset -a   every array, each with its elements
//	typeset -ax  what the two letters together select, which is the one
//	             thing the panel does not agree about — see
//	             Semantics.DeclarationListingFilter
//
// It writes nothing at all until #1868: the letter was read as a filter and
// then given up on, so `declare -x`, the common way to dump an environment as
// declarations, came back empty at status 0.
//
// The bool is whether this is a shape it answers at all. A line whose letters
// ask for something else — a tie, a print — is not a listing and is left to
// the caller.
func (r *Runner) declarationListing(f declareFlags) (int, bool) {
	if withoutListingLetters(f) != (declareFlags{}) {
		return 0, false
	}
	if withoutMatching(f) == (declareFlags{}) {
		// Nothing was written but the sign. Under a minus that is the bare
		// listing — the truly bare word reaches here too, which is the one
		// row that was already right — and under a plus it is the same walk
		// with the values left off.
		if f.remove {
			// The same names the valued listing walks, the produced ones
			// included: measured 2026-10-01 on zsh 5.9.2, a bare `typeset +`
			// names RANDOM, SECONDS, TTY, USERNAME, the prompts, `argv`,
			// `pipestatus` and `prompt` exactly as a bare `typeset` lists
			// them, and here it named none (#5157).
			names, produced, listing := r.listedNames()
			if r.unspecified {
				return r.status, true
			}
			return r.declarationNameListingOf(names, produced, listing, f.plusAlone), true
		}
		if f.minusAlone && !r.signAloneListingCarriesAttributeWords() {
			// The minus written alone is every variable with its value and
			// no attribute words, which is the `set` listing's row rather
			// than the bare word's — measured, see the field.
			return r.setListing(), true
		}
		return r.bareDeclarationListing(), true
	}
	if !f.attributeLetterWritten() && !f.inert {
		// Nothing was written that a name could *carry*: `-g` and `+g` say
		// where a declaration lands rather than what a name is, so the
		// letter drops out and the whole table is the answer, values and
		// all. Measured on both signs, and `+gx` writing what `+x` writes
		// is the same fact from the other side.
		return r.bareDeclarationListing(), true
	}
	keep, answered := r.attributeFilter(f)
	if !answered {
		return r.status, true
	}
	if keep == nil {
		// A letter this dialect spells and this engine records nothing for
		// — see Semantics.DeclareOptionsWithoutEffect. It is still an
		// attribute to select on and no name here carries it, so the
		// listing is empty rather than whole: measured 2026-09-10, both
		// `typeset -z` and `typeset +z` are 0 with not one byte, where
		// `typeset -g` on the same table writes every name.
		return 0, true
	}
	// The produced parameters are candidates here exactly as they are under
	// the unfiltered `-p`, and the letter is what decides which of them
	// stay. Measured 2026-09-20, one letter per script file under `env -i
	// PATH=/usr/bin:/bin LC_ALL=C`, bash 5.3.20 in a shell that has read
	// nothing: `declare -a` names BASH_ARGC, BASH_ARGV, BASH_LINENO,
	// BASH_SOURCE, DIRSTACK, FUNCNAME and GROUPS, `declare -A` names
	// BASH_ALIASES and BASH_CMDS, and `declare -i` names BASHPID, RANDOM and
	// SRANDOM — while `declare -x` and `declare -r` name none, because no
	// produced parameter carries either attribute.
	//
	// This engine wrote **one** row for `declare -a` — the stored
	// BASH_VERSINFO — while its own `declare -p` wrote all eight, so the
	// names were registered and the filtered walk was the one place that
	// could not see them.
	names, produced, listing := r.listedNames()
	if r.unspecified {
		return r.status, true
	}
	if f.added {
		// Some letter that names an attribute was written with a *minus*,
		// which is the filtered listing carrying values — `declare -x`
		// writing `declare -x e="1"` and `typeset -a` writing `q=( a b )`.
		// The same names the plus form selects, written as rows instead of
		// as bare names, so the two cannot come to disagree about which
		// names those are (#1868).
		return r.declarationFilteredListing(names, produced, listing, keep), true
	}
	return r.declarationFilteredNameListing(names, produced, listing, keep), true
}

// withoutListingLetters is one declaration's letters with every letter a
// listing knows how to read taken out, so that "this line asks for nothing
// else" is one comparison rather than a list of fields a new attribute would
// silently fall off the end of — the reason withoutMatching is written the
// same way.
//
// What is deliberately *not* cleared is the point of it: `T`, `h`, `p` and
// the function letters stay, so a line carrying one is not a shape this
// answers and falls through to the branch that does.
func withoutListingLetters(f declareFlags) declareFlags {
	f.integer, f.integerOff, f.base, f.baseNamed = false, false, 0, false
	f.float, f.floatExponent, f.precision, f.precisionNamed = false, false, 0, false
	f.widthLetter, f.widthZeroFill, f.widthConflicted = 0, false, false
	f.width, f.widthNamed = 0, false
	f.justificationWidth, f.justificationNamed = 0, false
	f.readonly, f.readonlyOff = false, false
	f.export, f.assoc, f.array = false, false, false
	f.lower, f.upper, f.capital = false, false, false
	f.unique, f.hidden = false, false
	f.traced = false
	f.global, f.globalOff, f.inert = false, false, false
	// The reference letter is a listing letter too — see attributeFilter,
	// where the measurement is. Without this line `declare -n` with no
	// operand was not a listing at all: it fell past declarationListing into
	// the declaration loop, which had no operand to declare, and wrote
	// nothing at 0 where bash writes every reference it has.
	f.nameref = false
	return withoutMatching(f)
}

// declareFunctions is `declare -f` and `-F` and `typeset +f`: the functions
// themselves, or only their names.
//
// One shell has each of these under `declare` and prints `-F` in its own two
// shapes — `declare -f name` per function when nothing narrows it, the bare
// name when an operand asked — so the shapes are written here the way `-t`'s
// kind words are: there is no second engine to hold a wording for.
//
// asDeclarations is what tells those two shapes apart, and it is the `-F`
// letter's rather than the listing's: measured 2026-09-10, bash 5.3 writes
// `declare -f f` for `declare -F` and `f` for `declare -F f`, while zsh 5.9.2
// writes the bare `f` for `typeset +f` with an operand and without one alike.
// So the letter carries the shape and the operand count only chooses between
// bash's two.
//
// A name is written **raw**, and that is measured rather than inherited from
// listedFunctionName: `function "a b" { :; }; typeset +f` writes `a b` with
// no quotes in zsh 5.9.2, where the same shell's body listing writes
// `'a b' () {`. A names-only listing is a list of names and not a program
// that reads back (#1576).
// narrowed says the caller has already chosen the population — a listing
// filtered by the marks its letters named — so an empty slice is an empty
// listing rather than a request for the whole table.
//
// locates is extended debugging asking for the line and the file after the
// name, and it is the caller's to decide rather than read here because the
// same option is off for the shape `-p` asks for — see LocatesFunctions and
// the call in declareBuiltin.
func (r *Runner) declareFunctions(names []string, narrowed, namesOnly, asDeclarations, locates, doPrint bool) int {
	named := len(names) > 0 || narrowed
	// Whether a *name* asked, which is not the same question and decides two
	// other things: `declare -F f` is the bare name where `declare -F` is a
	// declaration line, and `declare -f f` is the body alone where `declare
	// -f` writes the attribute line after a body that has one. A narrowed
	// listing is the *table* filtered rather than a name asked for, and bash
	// 5.3.20 writes both of those for it — `declare -Fr` is `declare -fr b`
	// and `declare -fr` is the body and then that same line (#3192).
	//
	// The `-p` word takes the first half of that back: `declare -fp f` is
	// the body *and* the attribute line, so it is `print` and not this flag
	// alone that decides the second one below (#4190).
	byOperand := len(names) > 0 && !narrowed
	if !named {
		// The script's own and not the prelude's: this listing is what a
		// state capture reads, and the prelude's functions are the shell's
		// (#1035, scriptFuncNames). A name asked for is still answered,
		// which is why only this branch narrows.
		names = r.scriptFuncNames()
	}
	status := 0
	for _, name := range names {
		fn, ok := r.reportedFunc(name)
		if !ok {
			// Silent, and 1 stands however many other names printed —
			// measured in both shells that can be asked. The **`-p` word**
			// is what may report instead, and it is a question of its own:
			// see Semantics.DeclarePrintReportsAMissingFunctionName, where
			// the panel splits differently from the variable spelling's.
			//
			// Asked only for a name an operand named, because that is where
			// the two readings differ: a whole-table listing collected the
			// names itself and has nobody's operand to report.
			if doPrint && byOperand && r.ask(r.sem().DeclarePrintReportsAMissingFunctionName,
				"`-p` reporting a name that is not there beside the function letter") {
				// The variable spelling's sentence and deliberately the same
				// one, with this builtin's own word in front of it: measured,
				// `declare -pf g nosuch` writes `g`'s body and then the same
				// `declare: nosuch: not found` a `declare -p nosuch` writes.
				r.diagf("%s: %s\n", r.inBuiltin,
					Wording(r.diag().DeclareNoSuchVariable, "%[1]s: not found", name))
			}
			if r.unspecified {
				return r.status
			}
			status = 1
			continue
		}
		switch {
		case !namesOnly:
			r.printf("%s", r.listedFunctionLine(name, fn))
			if !byOperand || doPrint {
				// And the attributes under the body, where this dialect has
				// them and this function holds some.
				//
				// The `-p` word puts the line back on a listing a name asked
				// for, which is the one form that writes both halves and the
				// whole of what it adds. Measured 2026-09-22 on bash 5.3.20
				// with `b` frozen: `declare -f b` is the body alone,
				// `declare -fp b` is the body and then `declare -fr b`, and
				// `declare -Fp b` is that line without a body. A listing
				// asked for by `-p` is what a state capture reads back, so
				// the body alone was a listing that said the function was
				// ordinary (#4190).
				r.printf("%s", r.functionAttributeLine(name))
			}
		case byOperand && asDeclarations && locates:
			// Extended debugging: the name, the line the definition begins
			// on and the file it was read from. See LocatesFunctions — it is
			// what a shell-level debugger needs to put a breakpoint
			// anywhere, and this shell already kept both halves.
			r.printf("%s %d %s\n", name, r.functionDefinitionLine(name, fn),
				r.functionDefinitionFile(name))
		case (byOperand && !doPrint) || !asDeclarations:
			// The bare name, which is what a names-only listing writes for a
			// name an operand asked about — and the `-p` word takes that
			// back, because it asks for the shape the line could be reissued
			// in. Measured 2026-09-21 on bash 5.3.20: `declare -F g` is `g`,
			// `declare -Fp g` is `declare -f g`, and `declare -F` with no
			// operand is `declare -f g` too. The call site below already
			// said so about the location this form leaves out; the branch
			// did not, so `-Fp` wrote the bare name (#4065).
			r.printf("%s\n", r.listedFunctionNameOnly(name, fn))
		default:
			r.printf("declare -f%s %s\n", r.functionAttributes(name), name)
		}
	}
	return status
}

// listedFunctionLine is one row of a body listing, terminator and all — what
// the shell writes for one function and nothing more.
//
// Every caller writes this string as it stands rather than adding a newline,
// because in one dialect there is no newline to add: ksh93 says the
// definition back verbatim and the text already ends with the character that
// ended the statement, so a listing under `-c` ends with a `;` and a bare
// listing of two functions runs them together. See
// Diagnostics.FunctionListingIsSourceText.
//
// A function still waiting for its body is asked about first. The text a
// listing writes in its place is the shell's own sentence about the name —
// see SetUndefinedFunctions — and the declaration it is marked on may well
// carry the source of the body it *used* to have, which is not what that
// shell writes there.
func (r *Runner) listedFunctionLine(name string, fn *syntax.FuncDecl) string {
	if _, undefined := r.undefinedFunction(name); undefined {
		return r.listedFunction(name, fn) + "\n"
	}
	if r.diag().FunctionListingIsSourceText && fn != nil && fn.SourceText != "" {
		return fn.SourceText
	}
	return r.listedFunction(name, fn) + "\n"
}

// listedFunction is a function said back whole, in the dialect's arrangement:
// the header the dialect writes — see Diagnostics.FunctionListingHeader —
// and the body laid out by its function layout.
//
// The header is the `name ()` form for every declaration, including one
// written with the `function` keyword, and that is measured rather than
// overlooked. #1406 is the same question asked of syntax.Print, where the
// answer is the other one: a tree carries FuncDecl.Keyword because ksh93's
// `typeset` needs it, so a *printer* that dropped it handed back a program
// whose locals leak. A listing does not, for two reasons that have to hold
// together — bash 5.3, bash 3.2 and zsh 5.9.2 all write `f () ` back for
// either spelling, which they may because `typeset` declares a local in both
// bodies there; and ksh93, which does write `function f { …; }` back, has no
// `-f` listing in this implementation to reach here at all. If one is added,
// this line is where the keyword has to come back — the body is all that
// goes through the printer, so the printer's fix does not reach it.
// Measured 2026-09-08 on bash 5.3.15, bash 3.2.57, zsh 5.9.2 and ksh93u+.
func (r *Runner) listedFunction(name string, fn *syntax.FuncDecl) string {
	if _, ok := r.undefinedFunction(name); ok {
		if row := r.diag().UndefinedFunctionListing; row != "" {
			// A shell whose rendering of a name still waiting is a
			// *declaration* rather than a body — no header, no braces, and
			// so nowhere for the block form below to go. See
			// Diagnostics.UndefinedFunctionListing.
			return Wording(row, "", r.listedFunctionNameIn(name))
		}
	}
	body := syntax.PrintWith(fn.Body(), r.functionLayout)
	body = r.tracedFunctionBody(name, body)
	if text, ok := r.undefinedFunction(name); ok {
		// A function whose body has not been read yet does not print its
		// tree: what stands between the braces is the shell saying what the
		// function is, and it is not in the tree to be printed. See
		// SetUndefinedFunctions. The header is still this listing's, so a
		// name that needs quoting gets it here and in one place.
		body = text
	}
	header := r.diag().FunctionListingHeader
	spelled, assignment := r.listedHeaderName(name)
	if assignment && r.diag().FunctionListingAssignmentNameHeader != "" {
		// The one name shape a bare header would not read back as a
		// definition, in the dialect that reaches for the keyword rather than
		// for quotes. See FunctionListingNameSpelling.
		header = r.diag().FunctionListingAssignmentNameHeader
	}
	if fn.Keyword && r.diag().FunctionListingKeywordHeader != "" {
		// The word the declaration was written with, put back — see
		// Diagnostics.FunctionListingKeywordHeader. Only the dialect that
		// runs the two bodies differently answers this, and it is the whole
		// of why the header is not one wording: the body goes through
		// syntax.Print, which keeps the keyword, and the header never
		// reaches it.
		header = r.diag().FunctionListingKeywordHeader
	}
	return Wording(header, "%[1]s () \n%[2]s", spelled, body)
}

// listedHeaderName is the name as this dialect writes it in a listing's header,
// and whether it is the one shape that wants a keyword in front.
//
// The two answers come from one place because they are one dialect's spelling:
// the column that reaches for the keyword is the column that never quotes, and
// a reader that asked them separately could produce `function 'a=2' () `, which
// is neither shell's. See [FunctionListingNameSpelling] for the measurement.
func (r *Runner) listedHeaderName(name string) (spelled string, assignment bool) {
	if r.diag().FunctionListingNameSpelling !=
		FunctionListingNameIsBareWithAKeywordForAnAssignment {
		return r.listedFunctionNameIn(name), false
	}
	return name, nameReadsAsAnAssignment(name)
}

// nameReadsAsAnAssignment reports whether writing this name in front of `()`
// would be read as an assignment rather than as a command word.
//
// A name and then an `=`, which is the shell's own rule for an assignment word
// and is why `=x` is not one: there is nothing in front of the `=` to be a
// name. Measured against bash 5.3.20 a name at a time — `a=2`, `x=` and
// `a=b=c` take the keyword and `=x`, `2f=x` and every name with no `=` in it
// do not.
func nameReadsAsAnAssignment(name string) bool {
	eq := strings.IndexByte(name, '=')
	return eq > 0 && isPlainName(name[:eq])
}

// listedFunctionNameOnly is one row of a **names-only** function listing.
//
// Raw, and that is measured rather than inherited from listedFunctionName:
// `function "a b" { :; }; typeset +f` writes `a b` with no quotes in zsh
// 5.9.2, where the same shell's body listing writes `'a b' () {`. A listing
// of names is a list and not a program that reads back (#1576).
//
// What the dialect may add is *punctuation that says which declaration this
// was*, which is one shell's answer alone: measured on ksh93u+, `f() { :; };
// function g { :; }; typeset +f` writes `f()` and then `g`. See
// Diagnostics.FunctionNameListing and its keyword half — the same pair the
// body listing's header is, for the same reason.
func (r *Runner) listedFunctionNameOnly(name string, fn *syntax.FuncDecl) string {
	spelling := r.diag().FunctionNameListing
	if fn != nil && fn.Keyword && r.diag().FunctionNameListingKeyword != "" {
		spelling = r.diag().FunctionNameListingKeyword
	}
	return Wording(spelling, "%[1]s", name)
}

// listedFunctionName is the name half of that header, written so the listing
// reads back as the definition it describes.
//
// Only one dialect can hold a name that needs anything done to it — see
// syntax.Dialect.FunctionKeywordNameIsAnyWord, under which the word after the
// keyword is the name whatever is in it — and that dialect quotes such a name
// when it writes one back. Measured 2026-09-08 on zsh 5.9.2 by defining
// `function "$n" { :; }` for each name and reading the first line of
// `functions`:
//
//	a-b   a.b   a!b   x1   1x   _x        bare
//	''    'a b'   'a;b'   'a|b'   'a$b'   quoted
//	'@#%'   'a*b'   'a{b'   'a}b'   'a=b'   'a~b'   'a]b'   'a^b'
//	'a'\''b'                                a quote inside the quotes
//
// So the bare set is the characters a name may hold and still read back as one
// ordinary command word: letters, digits, `_`, and `! % + , - . / : @`, in any
// position — a leading digit and a trailing `-` are both bare. It is measured
// over all thirty-two printable ASCII punctuation marks and is **not**
// syntax.Dialect.FunctionNamePunctuation, which is a different question with a
// different answer: `#`, `]` and `^` are names to the parser and are quoted
// here.
//
// Nor is it interp/minimalquote.go's table, though it looks like it. That one
// answers `${(q-)…}`, where `~` and `=` are special only at a word's start, so
// `a~b` and `PATH=/x` come back bare; here they are quoted wherever they sit,
// a command word being read differently from a value. Two tables because the
// measurements differ, said here so the next reader does not fold them.
func listedFunctionName(name string) string {
	if name != "" && !strings.ContainsFunc(name, functionNameNeedsQuotes) {
		return name
	}
	return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'"
}

// listedFunctionNameIn is listedFunctionName in this shell's locale: a name
// holding a byte the locale cannot print is written in `$'…'` where the
// dialect does that, and quoted or left bare as before otherwise. See
// Diagnostics.FunctionListingNameDollarQuotes.
func (r *Runner) listedFunctionNameIn(name string) string {
	if r.diag().FunctionListingNameDollarQuotes {
		if q, ok := r.dollarQuotedFunctionName(name); ok {
			return q
		}
	}
	return listedFunctionName(name)
}

// dollarQuotedFunctionName writes name in `$'…'` if the locale cannot print
// some byte of it, and reports false — nothing to do — otherwise. Measured
// 2026-10-01 on zsh 5.9.2 by defining each name through `functions[$n]=:` and
// reading the first line of `functions -- $n`, under LC_ALL=C and under
// en_US.UTF-8:
//
//	$'a\tb'  $'a\nb'             tab and newline by name, in both locales
//	$'a\C-Ab'  $'a\C-[b'  $'a\C-Mb'   every other control as \C- and the
//	$'a\C-?b'                     byte with 0x40 flipped, DEL as \C-?
//	$'a\M-\C-_b'                  0x80–0x9f as \M- and the byte below it,
//	                              in both locales
//	\303\251 (é)                  printable in both, so bare — under C a
//	a\240b                        byte from 0xa0 up is printable
//	$'a\M- b'                     but not to UTF-8, where a lone one is not
//	$'\343\M-\C-C\M-\C-L' (ヌ)      C: the printable byte as it is, the
//	ヌ                             others as above; UTF-8 prints the whole
//	$'\M-\C-E' (U+0085)           an unprintable character is its code
//	                              point, under UTF-8
//	$'a\'b\t'  $'a\\b\t'          the quote and the backslash escaped,
//	$'a"b\t'  $'a$b\t'  $'a b\t'   nothing else
func (r *Runner) dollarQuotedFunctionName(name string) (string, bool) {
	utf := r.localeEncoding() == localeUTF8
	if r.localeEncoding() == localeUnnamed && strings.ContainsFunc(name, func(c rune) bool { return c >= 0x80 }) {
		utf = r.unsetLocaleIsUnicodeAware()
	}
	type piece struct {
		text      string
		printable bool
		meta      int // the byte to render, for an unprintable piece
	}
	var pieces []piece
	unprintable := false
	for i := 0; i < len(name); {
		c := name[i]
		if utf && c >= 0x80 {
			rn, size := utf8.DecodeRuneInString(name[i:])
			if rn == utf8.RuneError && size <= 1 {
				pieces = append(pieces, piece{meta: int(c)})
				unprintable = true
				i++
				continue
			}
			if unicode.IsPrint(rn) {
				pieces = append(pieces, piece{text: name[i : i+size], printable: true})
				i += size
				continue
			}
			unprintable = true
			if rn < 0x100 {
				pieces = append(pieces, piece{meta: int(rn)})
			} else {
				for j := i; j < i+size; j++ {
					pieces = append(pieces, piece{meta: int(name[j])})
				}
			}
			i += size
			continue
		}
		if c < 0x20 || c == 0x7f || c >= 0x80 && c < 0xa0 {
			pieces = append(pieces, piece{meta: int(c)})
			unprintable = true
		} else {
			pieces = append(pieces, piece{text: name[i : i+1], printable: true})
		}
		i++
	}
	if !unprintable {
		return "", false
	}
	var b strings.Builder
	b.WriteString("$'")
	for _, p := range pieces {
		if p.printable {
			for k := 0; k < len(p.text); k++ {
				if p.text[k] == '\'' || p.text[k] == '\\' {
					b.WriteByte('\\')
				}
				b.WriteByte(p.text[k])
			}
			continue
		}
		c := p.meta
		if c >= 0x80 {
			b.WriteString(`\M-`)
			c &= 0x7f
		}
		switch {
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == 0x7f:
			b.WriteString(`\C-?`)
		case c < 0x20:
			b.WriteString(`\C-`)
			b.WriteByte(byte(c + 0x40))
		case c == '\'' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(byte(c))
		default:
			b.WriteByte(byte(c))
		}
	}
	b.WriteByte('\'')
	return b.String(), true
}

// functionNameNeedsQuotes is the bare set above, read one rune at a time.
func functionNameNeedsQuotes(c rune) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return false
	case c == '_':
		return false
	case strings.ContainsRune("!%+,-./:@", c):
		return false
	}
	// Every byte above ASCII goes bare too, which is the same reading
	// syntax.Dialect.FunctionNamePunctuation takes of a name written in
	// another script. Measured: `function ä { :; }; functions` is `ä () {`.
	return c < 0x80
}

// markReadonly freezes a name.
//
// Undone in one dialect: zsh's `typeset +r` takes the attribute back off, and
// bash and ksh93 refuse to. So `+r` is an answered question rather than a
// no-op — see removeReadonly and Semantics.ReadonlyAttributeCanBeRemoved. The
// note that used to stand here said no shell in the panel could unfreeze a
// name, and it had been measured on bash and ksh93 alone (#1168).
//
// A name the running declaration is also assigning to as an operand is frozen
// *after* that assignment rather than now: see the freezing field and
// applyDeferredFreeze. `declare -ar A=(x y)` is one command, and the value it
// carries cannot be refused by the attribute it carries beside it.
func (r *Runner) markReadonly(name string) {
	if r.DeferredParameter(name) {
		// A freeze the script asked for over a name that is still waiting
		// on its first reference, which is the one route by which one of
		// these names carries a `readonly` word a listing has to write. The
		// dialect's own registrations run before the deferral roster is
		// installed, so this is never reached by one — see
		// Runner.readonlyByDeclaration and Runner.deferredParameterRow.
		if r.readonlyByDeclaration == nil {
			r.readonlyByDeclaration = map[string]bool{}
		}
		r.readonlyByDeclaration[name] = true
	}
	// The declaration is freezing a name its own command's prefix is holding,
	// in the column where that keeps the prefix's value for the shell. Ahead
	// of the deferred freeze below, because the keeping is about this command
	// either way and the deferral only moves *when* the attribute lands. See
	// Runner.keepThePrefixEntry.
	r.keepThePrefixEntry(name)
	if r.freezing[name] {
		r.freezeAfter = append(r.freezeAfter, name)
		return
	}
	r.freezeWithoutDeferring(name)
}

// freezeWithoutDeferring is markReadonly for a name whose operand is **not**
// this declaration's own value, so the deferral markReadonly makes would be
// excusing an assignment the attribute is meant to refuse.
//
// The array half of a tie is the caller. `typeset -rT TT tt=(a b)` looks like
// one command carrying a value, and in the shell being modeled it is not:
// the value a tie declaration carries is the **scalar's**, and a literal on
// the array half is an ordinary assignment arriving after the freeze.
// Measured 2026-09-27 on zsh 5.9.2 under `-f` from a script file:
//
//	typeset -rT TT tt=(a b)   tt: read-only variable, 1, nothing after it
//	typeset -rT TT=x:y tt     n=2, TT is x:y — the scalar's value is taken
//	typeset -T  TT tt=(a b)   n=2, TT is a:b — with no freeze it is stored
//
// The second and third rows are the controls, and they are what keep this
// from being "a tie refuses a value": the same literal on the same half is
// taken when the line has no `-r`, and the scalar half's value is taken when
// it has (#4874).
func (r *Runner) freezeWithoutDeferring(name string) {
	r.keepThePrefixEntry(name)
	r.attrSet(name, attrReadonly)
}

// removeReadonly answers a plus form that asked for the readonly attribute
// back off a name — `typeset +r x`.
//
// One dialect grants it and two refuse, and the refusal is the ordinary
// readonly refusal through a declaration rather than a sentence of its own:
// see Semantics.ReadonlyAttributeCanBeRemoved. Nothing is asked about a name
// that is not frozen, which is every `typeset +r` a script writes to make
// sure a name is writable — the plus form on a free name reports 0 and says
// nothing in all three shells that spell it.
//
// hasValue is whether the same operand also carries an assignment, and it
// decides which of the two refusals speaks. `typeset +r x=5` on a frozen name
// is refused as an *assignment* — measured, and it is the shape that tells
// the two apart: ksh93 answers the valueless form in its builtin location
// with the builtin named and this one in the plain line form. So a plus form
// with a value says nothing here and lets the assignment behind it report.
//
// The freeze is dropped before that assignment rather than after, which is
// the whole of what the shell that grants this does: `typeset -r x=1;
// typeset +r x=5` leaves 5 there.
func (r *Runner) removeReadonly(name string, hasValue bool) int {
	if !r.attrHas(name, attrReadonly) {
		return 0
	}
	if r.ask(r.sem().ReadonlyAttributeCanBeRemoved,
		"the readonly attribute being taken off a name") {
		r.attrClear(name, attrReadonly)
		return 0
	}
	if r.unspecified || hasValue {
		return r.status
	}
	r.refuseReadonly(name, attributeRatherThanAValue)
	return r.status
}

// applyDeferredFreeze freezes the names markReadonly held back, now that the
// declaration's own operand assignments have landed.
//
// Held as a list rather than a set because nothing here depends on the order
// and a list says so: the same name twice freezes once either way.
func (r *Runner) applyDeferredFreeze() {
	for _, name := range r.freezeAfter {
		r.attrSet(name, attrReadonly)
	}
	r.freezeAfter = nil
}

// operandNames is the set of names a command assigns to as operands — the
// `a=(x y)` written after a declaration utility's own word.
//
// Nil when there are none, which is every command that is not a declaration
// with an array in it, so the lookup markReadonly makes costs a nil map read.
func operandNames(c *syntax.SimpleCmd) map[string]bool {
	var names map[string]bool
	for _, a := range c.Assigns {
		if !a.Operand {
			continue
		}
		if names == nil {
			names = map[string]bool{}
		}
		names[a.Name] = true
	}
	return names
}

// arrayLiteralOperands is the subset of operandNames whose operand is an
// array literal — `typeset -i z=(1 2)` rather than `typeset -i z=1`.
//
// Beside operandNames rather than folded into it because the two answer
// different questions of the same list: that one is "which names is this
// declaration about to assign", which decides when a freeze may land, and
// this one is "what shape is the value", which decides whether the letters
// and the value are the same kind. See Runner.literalOperands.
func arrayLiteralOperands(c *syntax.SimpleCmd) map[string]bool {
	var names map[string]bool
	for _, a := range c.Assigns {
		if !a.Operand || !a.IsArray {
			continue
		}
		if names == nil {
			names = map[string]bool{}
		}
		names[a.Name] = true
	}
	return names
}

// exportRefusesACompound reports — and refuses — an export letter written over
// a name whose value is a compound variable, which is the one kind the
// environment has no representation of at all.
//
// A correction rather than an axis: one dialect in the panel has the fourth
// kind, so there is no second answer to choose between. Measured 2026-09-14 on
// ksh93u+ 2012-08-01, `env -i PATH=/usr/bin:/bin` with a scratch HOME, over
// `-c`, a script file and standard input alike — status 1 and the script ends
// in each:
//
//	export c=(a=1)               export: c: only simple variables can be exported
//	c=(a=1); export c            the same
//	c=(a=1); typeset -x c        typeset: c: only simple variables can be exported
//	typeset -Cx c=(a=1)          the same
//	typeset -x a=()              typeset: a: only simple variables can be exported
//	c=(a=1); typeset -Cx d=c     typeset: d: only simple variables can be exported
//
// The last row is why the name reported is the operand's and not the value's:
// the copy names `d`. The fifth is why an *empty* parenthesized literal
// belongs here — `a=()` is a compound in that shell, not an empty array, which
// is what its own `typeset -p a` says.
//
// Two neighbors are the control, and both are taken at 0 there: `typeset -x
// a=(p q)` exports an index array and `typeset -Ax m` a table. So it is the
// compound alone and not every parenthesized value, which is what keeps this
// from being a refusal of arrays wearing a compound's name.
//
// The three ways a name is one on this line are all asked, because they are
// three different moments: it is already a compound, the `-C` letter is making
// it one, or the operand carries a compound literal for it to become. A check
// that waited for the store would have let the attribute land first.
func (r *Runner) exportRefusesACompound(name string, f declareFlags) bool {
	if !f.export || f.remove || r.diag().CompoundIsNotExportable == "" {
		return false
	}
	if !r.isCompoundVariable(name) && !f.compoundVar && !r.compoundOperands[name] &&
		// And a **member** of a compound that stands, which is a name the
		// word takes and then refuses in these same words: `typeset
		// zz=(a=1); export zz.a` is `export: zz.a: only simple variables can
		// be exported`, and with a value it names `zz.a` rather than the
		// whole operand. See Runner.scalarMemberStands, where the rows that
		// narrow it are.
		!r.scalarMemberStands(name) {
		return false
	}
	r.fatal("%s\n", Wording(r.diag().CompoundIsNotExportable,
		"%[2]s: %[1]s: only simple variables can be exported",
		name, r.builtinComplaintName(r.inBuiltin)))
	return true
}

// compoundLiteralOperands is arrayLiteralOperands narrowed to the parenthesized
// operands whose items are *assignments* — a compound variable's body — which
// is the shape the parser kept apart as Assign.Members.
//
// Two functions rather than one map with two bits in it, because the two are
// read by different questions and one of them existed first: widening
// literalOperands to carry a kind would have made every caller of it decide
// something none of them was asking.
func compoundLiteralOperands(c *syntax.SimpleCmd) map[string]bool {
	var names map[string]bool
	for _, a := range c.Assigns {
		if !a.Operand || a.Members == nil {
			continue
		}
		if names == nil {
			names = map[string]bool{}
		}
		names[a.Name] = true
	}
	return names
}

// integerValue evaluates an assignment to a name declared integer.
//
// An empty assignment is zero rather than nothing, and a name that is not set
// is zero rather than an error — `n=abc` leaves 0 and says nothing, because
// `abc` is a perfectly good expression whose value happens to be unset. Text
// that will not parse *is* an error, and a fatal one: bash and zsh both stop
// the script rather than store something.
func (r *Runner) integerValue(text string) (string, bool) {
	v, ok := r.integerNumber(text)
	if !ok {
		return "", false
	}
	return itoa(v), true
}

// integerNumber is integerValue before the number is written down.
//
// Its own function because `+=` wants the number rather than the text: an
// attributed name adds, so the value it holds and the expression on the right
// have to meet as integers, and neither of them is the answer on its own.
// Folded out of integerValue rather than copied beside it — the parse, the
// dialect it parses under and the wording of both failures are one thing, and
// a second evaluator here is the shape that has cost this tree seven bugs.
func (r *Runner) integerNumber(text string) (int, bool) {
	if n, ok := r.zeroPaddedInteger(text); ok {
		return n, true
	}
	if r.unspecified {
		return 0, false
	}
	// The blanks are kept on the text itself, because a failure quotes it
	// back with them: measured 2026-10-16, `typeset -i n; n=' 1+ '` is
	// `1+ : arithmetic syntax error … (error token is "+ ")` on bash 5.3.20
	// and ` 1+ : more tokens expected` on ksh93u+, and a line `mapfile`
	// stores with its newline is quoted with the newline (#6709).
	written := text
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	if n, ok := plainDecimal(text); ok && plainDecimalShortcut {
		// A number and nothing else, which every reader agrees about. It is
		// most of what an integer name is assigned, and reading it needs no
		// expression parser — building one per assignment was 30MB of a
		// real start's allocation (#5873).
		return n, true
	}
	text = written
	e, err := r.readArithText(text, arithReadAsWritten)
	if err != nil {
		r.typedValueFatal(r.diag().ParseFailure(err))
		return 0, false
	}
	v, err := r.evalArith(e)
	if err != nil {
		// Worded where every other arithmetic failure is worded, so the
		// value is quoted back the way the dialect quotes an expression:
		// `typeset -i b; b=0x` is `0x: arithmetic syntax error` in ksh93,
		// where the raw error said `arithmetic syntax error` with nothing
		// named at all. The blamed text is the assignment's own value, blanks
		// and all, as it was written (#2420, #6709).
		if r.arithNounsetNamedTheParameter {
			// Already fatal and already carrying the status that route gives
			// a `set -u` refusal — 127 from a `-c` string in bash, which
			// Runner.fatal would put its own 1 over. See
			// Runner.arithNounsetRefusal.
			//
			// The refusal is the shell's own rather than the declaration's
			// — the same split `let` makes, and for the same reason — so it
			// keeps diagf and does not go through the naming rule below.
			r.diagf("%s\n", r.arithFailure(text, err))
			return 0, false
		}
		// mathFatalf rather than fatal: this is the evaluator's sentence
		// raised through a builtin, and each column names the builtin for it
		// exactly where it names one for `let`. See Runner.mathFatalf.
		r.typedValueFatal(r.arithFailure(text, err))
		return 0, false
	}
	return v, true
}

// declaredNameWithoutValueIsEmpty answers whether a declaration with no value
// sets the name, and decides what an unanswered vector does about it.
//
// The disagreement is one question — see
// Semantics.DeclaredNameWithoutValueIsEmpty — and the *word* it is written on
// decides whether a vector that has not answered refuses or reads. `export
// name` and `readonly name` are POSIX's own spellings, in 2.14, and a script
// that says either is asking for an attribute rather than for a value; every
// shell in the panel runs both. So an unanswered vector reads them the way
// four of the five columns do rather than refusing a line the standard
// mandates, which is the bargain BackgroundJobInput and the `getopts` answers
// in CoreSemantics already strike.
//
// `typeset`, `declare` and `local` are nobody's standard, and they ask: a
// dialect that means to spell a declaration has to say what its declarations
// leave behind.
func (r *Runner) declaredNameWithoutValueIsEmpty(standardWord bool) bool {
	if standardWord {
		return r.sem().DeclaredNameWithoutValueIsEmpty == Yes
	}
	return r.ask(r.sem().DeclaredNameWithoutValueIsEmpty,
		"a declaration without a value setting the name")
}

// declarationOwnsTheStandingEmpty is what a declaration naming an attribute
// does to a name a *previous* declaration left with no value of its own: the
// name now holds the empty string in its own right, and a child is told about
// it.
//
// Only reachable where a valueless declaration sets the name at all — see
// Semantics.DeclaredNameWithoutValueIsEmpty and Runner.declaredEmpty — so it
// is core rather than an axis: the dialects that leave such a name unset have
// no record here to clear.
//
// Measured 2026-09-12 on zsh 5.9.2, `-f`, `env -i`, reading a real child's
// environment with `env`:
//
//	typeset -x A; env                        nothing
//	typeset -x A; typeset -x A; env          A=
//	typeset -x A; export A; env              A=
//	typeset -x A; readonly A; env            A=
//	typeset -x A; typeset +r A; env          A=
//	typeset A;    export A; env              A=
//	typeset -x A; typeset A; env             nothing
//	typeset -x A; typeset -p A; env          nothing
//
// The last two are what the guard is for and what makes this "naming an
// attribute" rather than "a second command": a bare `typeset A` over a name
// that already holds something is a *listing* in that shell rather than a
// declaration, and so is `typeset -p`. Neither changes what the child is
// told; every line that writes a letter, or is spelled with one of the words
// that is an attribute, does.
//
// It is a real difference and not a corner. `typeset -x V` then `export V` is
// how a script declares an exported name it means to fill in later, and the
// child was told nothing about it here — a `make`-style wrapper that exports
// its variables up front handed them all over as absent.
func (r *Runner) declarationOwnsTheStandingEmpty(name string) {
	r.attrClear(name, attrDeclaredEmpty)
}

// zeroPaddedInteger answers a value written as a digit string with a leading
// zero, where the dialect reads one in decimal — see
// Semantics.IntegerAssignmentReadsALeadingZeroAsDecimal. The second result is
// whether that reading applied at all; everything else goes on to the
// arithmetic parse below it.
//
// Asked here rather than inside the arithmetic evaluator because it is the
// *assignment* that splits and not the expression: measured 2026-09-10 on
// ksh93u+, `$((010))` is 8 and `typeset -i d=010` is 10 in the same shell, so
// the two are different readers there and a fix routed through the evaluator
// would move both.
//
// The shape is the whole of what is asked, and each edge of it is measured on
// the shell that reads decimal:
//
//	typeset -i d=010    10   the digits, in decimal
//	typeset -i d=-010  -10   a sign belongs to the number
//	typeset -i d=09      9   an invalid octal digit is just a digit
//	typeset -i d=0       0   one digit is no disagreement at all
//	typeset -i d=" 010 " 8   not a number, so the expression reader has it
//	typeset -i d=010+1   9   an expression, and octal inside it
//	typeset -i d=0x10   16   a prefix both readers agree about
//
// So the text has to be the number and nothing else — no spaces around it, no
// operator in it — which is what tells an assignment of a padded number apart
// from an expression that happens to start with one.
func (r *Runner) zeroPaddedInteger(text string) (int, bool) {
	if !zeroPadded(text) {
		return 0, false
	}
	if r.sem().ArithLeadingZeroIsOctal != Yes {
		// The two readings agree: nothing made the zero octal, so the
		// expression reader already answers ten for `010`. Asking a dialect
		// to choose between two identical answers is the shape that refuses
		// a line no shell disagrees about.
		return 0, false
	}
	if !r.ask(r.sem().IntegerAssignmentReadsALeadingZeroAsDecimal,
		"a zero-padded number assigned to an integer name") {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		// Out of range for this machine's int, which the expression reader
		// below reports in its own words rather than this one guessing.
		return 0, false
	}
	return n, true
}

// plainDecimalShortcut switches the reading below on; a variable so a test
// can put the same text through the expression reader and compare.
var plainDecimalShortcut = true

// plainDecimal reads text that is an optional minus sign and then decimal
// digits with no leading zero, short enough that it cannot overflow. That is
// the shape whose value every arithmetic reader agrees about: no base prefix,
// no octal question (a leading zero is zeroPaddedInteger's, and ahead of this),
// no name to look up and no operator to apply. Anything else is false and goes
// to the expression reader.
func plainDecimal(text string) (int, bool) {
	digits := strings.TrimPrefix(text, "-")
	if digits == "" || len(digits) > 18 || (digits[0] == '0' && len(digits) > 1) {
		return 0, false
	}
	// Accumulated here rather than handed to strconv.Atoi, which would walk
	// the digits again: eighteen of them cannot overflow a machine word.
	n := 0
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	if len(digits) < len(text) {
		n = -n
	}
	return n, true
}

// zeroPadded reports whether text is a decimal digit string, optionally
// signed, whose first digit is a zero standing in front of another — the one
// shape the two readings answer differently.
func zeroPadded(text string) bool {
	digits := strings.TrimPrefix(strings.TrimPrefix(text, "-"), "+")
	if len(digits) < 2 || digits[0] != '0' {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// defaultFloatPlaces is how many decimal places `-F` writes with no number
// after it. Ten in both shells with the attribute — measured 2026-09-07,
// `typeset -F x=1.5` is `1.5000000000` in zsh 5.9.2 and ksh93 alike — so it
// is a constant and not a table: a dialect field with one value in every
// dialect records an agreement as though it were a choice.
const defaultFloatPlaces = 10

// floatPlaces is the precision a float name renders in, which is the number
// its letter named or the default where it named none.
//
// Zero is the absence of a number rather than a request for no decimal
// places at all: `typeset -F 0 x=3.9` is `3.9000000000` in zsh, the same as
// the bare letter. ksh93 disagrees and this follows zsh, which is the only
// dialect the attribute is given to — see #1461.
func floatPlaces(prec int) int {
	if prec <= 0 {
		return defaultFloatPlaces
	}
	return prec
}

// typedValueFatal is mathFatalf for a value a typed name would not take. Where
// a declaration's own numeric letter is what evaluates it, one dialect ends
// the script at 0 rather than the fatal status: `false; integer x=1/0` exits
// 0 in zsh 5.9.2, where `integer x; x=1/0` exits 1 (#5677). The status is
// carried the way a failed `case` subject's is, so an `always` half reads 0
// and a subshell exits 0. See Semantics.DeclaredTypedValueFailureLeavesZero.
//
// The sentence is already worded; every caller has one in hand.
func (r *Runner) typedValueFatal(sentence string) {
	if c := r.typedValueCatch; c != nil && !c.caught {
		// A builtin is storing and decides what the failure costs itself.
		// See Runner.catchingATypedValueFailure.
		c.caught, c.sentence = true, sentence
		return
	}
	if r.declarationEvaluatesItsValue && r.ask(r.sem().DeclaredTypedValueFailureLeavesZero,
		"a declaration's typed value that will not evaluate leaving 0") {
		saved := r.failedExpansionStatus
		r.failedExpansionStatus = failedExpansionLeavesZero
		defer func() { r.failedExpansionStatus = saved }()
	}
	r.typedValueFailed("%s", sentence)
}

// typedValueFailed is what a value a typed name will not take costs once no
// builtin has taken the failure to decide for itself: the end of the script,
// or, in the dialect that reads it as a failed expansion, the rest of the
// line. The one door for the assignment's cost, which `read` and `getopts`
// reach as well where they answer that they pay it. See
// Semantics.TypedValueFailureGivesUpTheLine.
func (r *Runner) typedValueFailed(format string, args ...any) {
	// Read rather than asked, which is failedExpansion's reason: where the
	// answer is not yes, ending the script is what every other column with a
	// typed name does and what this path always did, so an unanswered axis
	// has a correct answer to fall back on rather than a missing one.
	if r.Route != RouteCommandString && r.sem().TypedValueFailureGivesUpTheLine == Yes {
		r.mathWrite(r.diagf, format, args...)
		r.setFatalStatus()
		if r.inBuiltin != "" {
			// The line's status is the failure's and not the builtin's own
			// return: `typeset n=1+`, `printf -v n %s 1+` and `getopts x n
			// -y` each leave the next line's `$?` at 1.
			r.fatalStatusSettled = true
		}
		r.giveUpPastBorrowedText()
		return
	}
	r.mathFatalf(format, args...)
}

// floatValue evaluates text as an arithmetic expression and answers the
// float it comes to, which is what a float name stores rather than the
// characters written: `typeset -F 3 x=1+2` is `3.000`.
//
// integerValue's sibling and deliberately not a flag on it: the two differ
// only in which half of an arithNum they keep, and a shared function with a
// bool would put that choice at every call site instead of in the one place
// the attribute is read.
func (r *Runner) floatValue(text string) (float64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	e, err := r.readArithText(text, arithReadAsWritten)
	if err != nil {
		r.typedValueFatal(r.diag().ParseFailure(err))
		return 0, false
	}
	v, err := r.evalNum(e)
	if err != nil {
		// arithFailure and mathFatalf, as integerNumber does: the float
		// letters reach the same evaluator and the same two questions — which
		// text the sentence quotes back, and which column names the builtin —
		// and answering them differently here left ksh93's `float a=1/0` as a
		// bare `divide by zero` where that shell writes `typeset: 1/0: divide
		// by zero` (#3342).
		r.typedValueFatal(r.arithFailure(text, err))
		return 0, false
	}
	return v.asFloat(), true
}

// declareEmpty is what declaring a name without a value does.
//
// The name is now local, or attributed, or both — but whether it also *exists*
// is a dialect's answer, so this is the one place that decides it and both
// `local` and `typeset` come through here.
func (r *Runner) declareEmpty(name string, fresh, keepsTheEnvironmentEntry, namesAnAttribute,
	leavesAnAttribute, inherits, standardWord bool,
) {
	// A declaration with no value asks nothing of the system: measured,
	// `local UID` in zsh 5.9.2 reads 501 and refuses nothing, where `local
	// UID=5` is the refusal. See Runner.SetAssignmentGuard.
	defer func(was bool) { r.declaringWithoutAValue = was }(r.declaringWithoutAValue)
	r.declaringWithoutAValue = true
	// A name that already holds a value is not one this declaration is
	// bringing into being, and nothing about being declared empties it:
	// `typeset -x v` on a `v=abc` leaves `abc` alone in all four shells that
	// spell the builtin, and so does `typeset -H h` on an `h=hid`. Emptying
	// it made a declaration that only meant to add an attribute destroy the
	// value it was adding it to.
	//
	// Inside a function the cell a shadow just made is new whatever the
	// caller held, which is what fresh says — measured, `v=5; function f {
	// typeset -i v; echo "[${v-UNSET}]"; }` reads UNSET in bash and ksh93 and
	// `0` in zsh, against `[5]` for the same line at the top.
	// A *second* declaration naming an attribute, over a name the first one
	// left with no value of its own. Read before anything else because the
	// paths below return early on their own — a re-read that changes nothing
	// stops there — and this is true whichever of them the line takes. Not
	// for a fresh cell: the record is keyed by name, so a local shadowing an
	// outer declared-empty name is the first declaration of *its* cell.
	owned := namesAnAttribute && !fresh && r.attrHas(name, attrDeclaredEmpty)
	if owned {
		r.declarationOwnsTheStandingEmpty(name)
	}
	if !fresh && r.declaredNameHolds(name) {
		if r.declarationStartsAnInheritedNameOver(name, keepsTheEnvironmentEntry) {
			// The name is being started over rather than added to, so it
			// falls through to the branches below as though it had been
			// holding nothing — which is what it is now holding.
			if r.unspecified {
				return
			}
		} else {
			if r.unspecified {
				return
			}
			if !r.rereadStandingValue(name) {
				return
			}
			// The one answer that starts the name over too: a compound value
			// discarded so the declaration can bring the name into being
			// afresh as a scalar of the declared type. Same fall-through and
			// for the same reason as above.
			if r.unspecified {
				return
			}
		}
	}
	if fresh && r.localKeepsTheOuterValue(name) && r.restoreTheOuterBinding(name) {
		// A name whose valueless local holds what it held outside, ahead of
		// every reading of an empty declaration. See
		// Runner.MarkLocalKeepsTheOuterValue.
		//
		// The outer value arrives as the outer text, after this line's
		// letters, so it is written again in the base the local carries:
		// `f(){ local -i 16 HISTSIZE; echo $HISTSIZE; }` is `16#1E` in zsh
		// 5.9.3, and `typeset -i 16 HISTSIZE; f(){ local -i HISTSIZE }`
		// holds `30` rather than `16#1E` (#7813).
		if r.attrHas(name, attrInteger) {
			r.rerenderInTheNewBase(name)
		}
		return
	}
	if keepsTheEnvironmentEntry && r.sem().ValuelessDeclarationLeavesTheNameUnset == Yes {
		// The standard's reading of `export name` and `readonly name`, and
		// of a declaration carrying either attribute: the name is left as
		// it was. See Semantics.ValuelessDeclarationLeavesTheNameUnset.
		//
		// Recorded as declared all the same where the shell's own reading
		// also leaves a valueless name unset, which is measured: with both
		// zsh options, `typeset -r R; ${(t)R}` is `scalar-readonly`, and with
		// POSIX_BUILTINS alone it is empty (#5439).
		if r.sem().DeclaredNameWithoutValueIsEmpty == No {
			r.attrSet(name, attrDeclaredHoldingNothing)
		}
		return
	}
	if r.declaredNameWithoutValueIsEmpty(standardWord) {
		// The array half of a tie is set empty in its own kind — no elements,
		// not an empty string — and the mirror carries that to the scalar. See
		// tielocal.go.
		if r.declaredEmptyTieArray(name) {
			return
		}
		// assignedAsTheCompoundView, because this is not a value the script
		// wrote: it is the empty a declared name holds, and where the letters
		// just declared an array or a table it is that compound's view. A
		// plain scalar store here would ask scalarOverCompound whether to
		// replace the compound the same declaration had brought into being,
		// and in the dialect that replaces, `local -a opts` left a string.
		//
		// Where every question that road asks answers "nothing to do", the
		// store is all it does, and that is most valueless declarations: the
		// road was about a seventh of what each name in `local a b c d e`
		// cost in zsh, the dialect that stores here (#6373). See
		// Runner.storesPlainly for the questions and why this form's road
		// answers them as an assignment's does. An integer declaration's
		// empty is folded to a number by the road's own fold, and that is the
		// one question the attribute adds.
		if r.storesPlainly(name, attrInteger|plainStoreClears) {
			r.releaseEnvCopy(name)
			if !r.attrHas(name, attrInteger) {
				r.varsPut(name, "")
			} else if v, ok := r.attributeFolded(name, ""); ok {
				r.varsPut(name, v)
			}
		} else {
			r.setVarAs(name, "", assignedAsTheCompoundView)
		}
		if owned {
			// Cleared above, and this is the branch that would put it
			// straight back.
			return
		}
		// Set by a declaration and not by an assignment, which the shell's
		// own reads cannot tell apart and a child can: see
		// Runner.declaredEmpty.
		r.attrSet(name, attrDeclaredEmpty)
		return
	}
	if r.unspecified {
		return
	}
	if fresh && r.prefixEntryIsInThisCell(name) {
		// The cell this declaration made is the one an assignment prefix put
		// a value in, so there is nothing here to empty: `f(){ local c;
		// declare -p c; }` called as `c=2 f` reads `declare -x c="2"`, and so
		// does the builtin's own prefix in `f(){ b=4 declare -r b; }`.
		// Measured 2026-09-16 in bash 5.3.20, ksh93u+ (`function f { typeset
		// c; … }`, the only form that scopes there) and BusyBox ash 1.37 —
		// the three columns that hide an outer value at all, so it is
		// unanimous and asked of nobody. zsh gives a declared name the empty
		// string and returns above; dash hides nothing, so neither reaches
		// this line. See Runner.prefixEntryShadowed (#3437).
		return
	}
	// The name is unset here, and whether it is *recorded* is the second
	// question — the one bash and ksh93 part on. Noted for every dialect and
	// asked of none: the axis is read where the record is, which is the
	// listing and nothing else, so `local u` — a line every dialect runs —
	// asks nothing. Only for an operand that named no attribute, because a
	// letter is already a record: every shell that has one lists `typeset
	// -i xyz` for a name holding nothing. See baredeclaration.go.
	// The script has asked for the enclosing binding rather than for
	// nothing, either through this declaration's own letter or through the
	// shell-wide name. Ahead of everything below, because all of it is about
	// a cell that holds no value and this one does: the bare-declaration
	// record would make a listing write `declare -- v` over an inherited
	// `v="OUTER"`, the ignore parameter would be taken out of view, and the
	// axis under it asks whether the outer value is *hidden* — which a cell
	// that has just been handed it has no occasion to ask.
	//
	// `fresh` is the same gate everything below keeps: a second declaration
	// of a name its own scope already made has no enclosing binding in front
	// of it. See localinherit.go for the measurement, and for why a scope
	// that held nothing falls through to the ordinary fresh binding.
	if fresh && inherits && r.restoreTheOuterBinding(name) {
		return
	}
	if !leavesAnAttribute {
		r.recordBareDeclaration(name)
	}
	// Whatever letters it carries, the name is one the shell has, which is
	// what a description reads. See attrDeclaredHoldingNothing.
	r.attrSet(name, attrDeclaredHoldingNothing)
	// Whether the *outer* value still shows through is a third disagreement,
	// and it only arises where a shadow was actually taken: `declare u` at
	// the top level leaves the global alone in every shell measured.
	//
	// Taken *by this declaration*, which is what `fresh` says and what the
	// question turns on. A second declaration of a name its own scope already
	// declared has no outer value in front of it — the value it would hide is
	// the local the first declaration made — and no shell hides that.
	// Measured 2026-09-06, `env -i`, from a file and through `-c` alike:
	// `f() { local FOO=x; local FOO; echo "[${FOO-UNSET}]"; }` reads `x` in
	// bash 5.3.15, bash as `sh`, bash 3.2.57 and zsh 5.9.2, and the ksh93
	// spelling `typeset FOO=x; typeset FOO` reads `x` in all four including
	// ksh93u+. `typeset -g FOO` after a `local FOO=x` is the same shape and
	// the same answer. It is a *different* function's declaration that hides:
	// `f() { local FOO=x; g; }; g() { local FOO; ... }` reads UNSET, and that
	// is the case this axis is about.
	//
	// Asking the scope instead of the declaration answered the two the same
	// way, so the value a function had just put in its own local was thrown
	// away by a line that only meant to name it again.
	if !fresh {
		return
	}
	// The cell this declaration made holds no value, so the parameter that
	// takes names out of a pathname expansion stops here exactly as `unset`
	// stops it. A *null* value assigned is a different state and leaves it
	// alone — measured, `GLOBIGNORE=a; GLOBIGNORE=` keeps hidden names
	// visible where `f(){ local GLOBIGNORE; echo *; }` does not see one.
	// See interp/ignorednames.go.
	r.ignoredNamesUnset(name)
	if r.ask(r.sem().ValuelessDeclarationHidesTheOuterValue, "a declaration without a value hiding the outer value") {
		r.hideVar(name)
	}
}

// declarationAssignmentResets is what a declaration that *assigns* does to the
// attributes the name was carrying. One shell resets them: the name keeps its
// value, the declaration's own letters land afresh, and no child is told about
// it again. The other two leave them alone, so this is a switch and not a rule.
// See Semantics.DeclarationAssignmentResetsTheAttributes.
//
// valueToo says the operand stores a plain value, and the reset then reaches
// the value attributes as well as the export one. It is called ahead of the
// store, because `typeset -i s=1; typeset s=2+3` holds `2+3` there: the
// integer letter is gone before the value is read. The appending routes pass
// false and keep the export-only reset they always had. Nothing measured says
// an append drops a value attribute: `typeset -p s+=5` over `-Z3` keeps it.
//
// namesExport is `-x` on the declaration, or the `export` word itself, which
// settles that one attribute outright.
//
// fresh is a binding this very declaration made, which starts with nothing to
// reset. A later declaration of the same local does reset: `function f {
// typeset -x s=2; typeset s=3; }` tells a child nothing in that shell (#5647).
// That is narrower than the rule that stood here, which exempted any name the
// running scope had shadowed.
func (r *Runner) declarationAssignmentResets(name string, fresh, namesExport, valueToo bool) {
	if r.optindKeptThroughThis(name) {
		// See Runner.KeepOptindThroughDeclarations.
		return
	}
	if fresh || r.caseLetterStands(name) {
		// A case letter already on the name keeps every attribute, export
		// included: `typeset -lx s=A; typeset s=7` is `typeset -x -l s=7`
		// there, and `typeset -lt s=A; export s=B` keeps the `-t`. A case
		// letter *on this declaration* does not count: `typeset -x s=1;
		// typeset -l s=B` drops the export.
		return
	}
	if valueToo {
		// A listing letter that folds nothing is not a case letter that
		// stands, and it goes with the reset: `typeset -l s=Bc; typeset +u
		// s; typeset s=XY` is `s=XY` in ksh93u+ (#5671). Only the dialect
		// that keeps such a record answers this function's question Yes.
		delete(r.caseListing, name)
	}
	exported := !namesExport && r.isExported(name)
	valued := valueToo && r.carriesAValueAttribute(name)
	if !exported && !valued {
		return
	}
	if !r.ask(r.sem().DeclarationAssignmentResetsTheAttributes,
		"a declaration that assigns resetting the attributes the name carried") {
		return
	}
	if exported {
		r.exportedPut(name, false)
	}
	if valued {
		r.attrClear(name, attrInteger)
		delete(r.integerBase, name)
		delete(r.floatPrecision, name)
		r.attrClear(name, attrFloatExponent)
		delete(r.floatExact, name)
		delete(r.fieldWidth, name)
		r.attrClear(name, attrTraced)
		r.attrClear(name, attrHidden)
		// Beside a numeric letter, `-l` and `-u` are long and unsigned
		// rather than case letters (see caseLetterStands), and they go with
		// the number.
		r.attrClear(name, attrLower)
		r.attrClear(name, attrUpper)
	}
}

// caseLetterStands reports whether the name carries `-l` or `-u` as a case
// letter. Beside a numeric letter the same two letters mean long and
// unsigned, and they keep nothing: `typeset -il s=1; typeset s=2+3` and
// `typeset -Fl s=1; typeset s=7` reset there like any other name, and so
// does `-iu` (#5663).
func (r *Runner) caseLetterStands(name string) bool {
	if r.attrHas(name, attrInteger) {
		return false
	}
	if _, float := r.floatPrecision[name]; float {
		return false
	}
	return r.attrHas(name, attrLower) || r.attrHas(name, attrUpper)
}

// plusLetterComesOffAfterTheValue reports whether a line whose letters are
// all plus-signed stores its value through the attributes the name still
// carries, before they come off. It is asked only where the answer could
// show: a case letter still on the name once the reset has run. A width with
// no case letter beside it is gone by then in the dialect that answers Yes.
//
// All plus, because that is what was measured. A line mixing the signs reads
// differently there (#5667). On a minus-only line the shaping changes nothing,
// since the store folds through the same letters, so no row tells that guard
// apart from its absence.
// See Semantics.PlusLetterComesOffAfterTheValueLands.
func (r *Runner) plusLetterComesOffAfterTheValue(name string, f declareFlags) bool {
	if f.letterSigns == "" || strings.Contains(f.letterSigns, "-") {
		return false
	}
	if !r.caseLetterStands(name) {
		return false
	}
	return r.ask(r.sem().PlusLetterComesOffAfterTheValueLands,
		"a plus-signed letter coming off after the line's value lands")
}

// carriesAValueAttribute reports whether the name carries one of the
// attributes a resetting declaration takes off with its value: the numeric
// letters and a base, a field width, the tag and the `-H` letter. Measured
// one letter at a time on ksh93u+ 2012-08-01: `-i`, `-i 16`, `-F2`, `-E`,
// `-Z3`, `-L4`, `-R4`, `-t` and `-H` all list as the bare `s=7` after
// `typeset s=7` (#5647).
func (r *Runner) carriesAValueAttribute(name string) bool {
	_, base := r.integerBaseOf(name)
	_, float := r.floatPrecision[name]
	_, width := r.fieldWidth[name]
	return r.attrHas(name, attrInteger) || base || float || width || r.attrHas(name, attrFloatExponent) ||
		r.attrHas(name, attrTraced) || r.attrHas(name, attrHidden)
}

// declarationStartsAnInheritedNameOver reports whether this declaration takes
// the name back to the state a *fresh* one would be in, having done so.
//
// The third answer to the question rereadStandingValue asks, on the one input
// where the two shells that re-read part company — see
// Semantics.InheritedValueSurvivesADeclaredType for the shape and what each
// part of it is guarding against. A shell that says no here discards a value
// the script never assigned rather than reading it back through the attribute
// that just arrived, so both the value and the export attribute go and the
// name reads as one this shell has never held.
//
// Asked *before* attributeWouldChange rather than inside rereadStandingValue,
// because the two questions have different inputs: the re-read is about a
// value the attribute would alter, and this is about where the value lives.
// An inherited `7` meeting `-i` and an inherited `UPPER` meeting `-u` are
// discarded by the shell that discards, and neither is a value any fold would
// touch — so asking behind that predicate would have answered the shape's
// commonest spelling with silence.
func (r *Runner) declarationStartsAnInheritedNameOver(name string, keepsTheEnvironmentEntry bool) bool {
	if keepsTheEnvironmentEntry {
		// `-x` or `-r` on this same command. Measured: `typeset -ix G` and
		// `typeset -ir K` keep an inherited value and re-read it, where
		// `typeset -x P; typeset -i P` — the same two attributes over two
		// commands — discards it, and so does any other extra letter. It is
		// the letters this command carries, not the ones the name has.
		return false
	}
	if !r.declaresAType(name) {
		// A declaration with nothing to say about a value leaves an
		// inherited name entirely alone everywhere: a bare `typeset`, `-x`
		// and `-r` all read the value back and still reach a child.
		return false
	}
	if _, own := r.varsLookup(name); own {
		// The script has assigned it, so the value is this shell's rather
		// than the one it was started with — and every shell re-reads or
		// waits over that, including the one that discards. `D=$D; typeset
		// -i D` is 0 in all three, which is what says the question is about
		// where the value lives.
		return false
	}
	if _, inherited := r.inheritedValue(name); !inherited {
		// Not an inherited value at all, so there is nothing here to
		// discard. declaredNameHolds counts an array and a keyed table as
		// something the name is holding, and a keyed table keeps no scalar
		// view for the check above to find — so `typeset -A m; m[k]=v;
		// typeset -i m` arrives here with a table and no value anywhere, and
		// without this it would be marked removed and written off the
		// environment for a value it never had.
		return false
	}
	if r.ask(r.sem().InheritedValueSurvivesADeclaredType,
		"a value the shell was started with surviving a declared type") {
		return false
	}
	if r.unspecified {
		return false
	}
	// Both halves, because the shell that does this drops both: the value,
	// and the export the name had by having arrived in the environment.
	//
	// Nothing is deleted from the scalar table, because by here there is
	// nothing in it: the check above returned already for a name this shell
	// holds a value of its own for. A `delete` beside these two read as
	// though it were doing the work and was a line no mutant could kill.
	//
	// The export record is written off rather than deleted, for the reason
	// unsetName has: deleting it puts the question back to the environment,
	// and the environment is precisely what still names this one. The removal
	// mark goes with it, so the inherited value is not read back by the
	// fallback either — and a later assignment lifts the mark without putting
	// the export back, which is what the shell that discards does.
	r.exportedPut(name, false)
	r.attrSet(name, attrRemoved)
	return true
}

// declaresAType reports whether the name carries one of the attributes that
// has something to say about a *value*: the integer letter and the two case
// letters, which are the three that share one answer wherever they are asked.
//
// Read off the name rather than off the declaration's flags because that is
// where applyAttributes has just put them, and because `integer n` — the
// spelling that carries the type in the word — never sets a letter at all.
func (r *Runner) declaresAType(name string) bool {
	return r.attrHas(name, attrInteger) || r.attrHas(name, attrLower) || r.attrHas(name, attrUpper) || r.capitalized[name]
}

// compoundNameHolds reports whether the name is holding an array or a keyed
// table — the two values a scalar re-read has nothing to say about.
func (r *Runner) compoundNameHolds(name string) bool {
	if ok := r.assocDeclared(name); ok {
		return true
	}
	a, ok := r.arraysLookup(name)
	// An array with nothing in it is not a value to start over from, and that
	// is measured rather than an artifact of how the store is kept: `typeset
	// -ia b=(); b=(5+5 6+6)` folds to `10 12` and keeps the letter in bash
	// 5.3.15, exactly as `typeset -ia b` with no literal at all does. It
	// matters because the array attribute *is* an empty store — see
	// markIndexed — so `typeset -ia b` would otherwise be a name already
	// holding a compound value and lose the letter to its first literal.
	return ok && a.Len() > 0
}

// compoundMeetingAnAttribute is what an attribute a declaration has just
// added makes of a compound value the name is already holding.
//
// Three answers where the scalar question has two, and the two shells that
// share the scalar answer disagree with each other about this one — see
// Semantics.CompoundAttributePolicy for the measurements and for why it is a
// second question rather than a widening of the first.
//
// The letter matters for one of the three answers and for that one only. A
// shell that replaces the compound with a scalar does so because the letter
// changed what *kind* of name it is, and a case letter changes no kind: in
// that dialect `arr=(a b); typeset -u arr` still reads `a b` with two
// elements where `typeset -i arr` leaves one. So the replacement is read for
// the type letter and the other two answers for every letter alike.
// The result says the compound value was discarded and the declaration
// should carry on as though the name had been holding nothing.
func (r *Runner) compoundMeetingAnAttribute(name string) (startedOver bool) {
	switch r.compoundAttribute() {
	case CompoundAttributeKeepsTheElements:
		// The elements stand and the attribute waits for the next write,
		// which is the same answer this shell gives a scalar. Written out
		// rather than left to the default so that all three answers are
		// visible here; nothing can tell it from the default, which is what
		// a mutation of the case label showed.
	case CompoundAttributeFoldsEveryElement:
		if a, ok := r.assocFor(name); ok {
			r.foldAssocElems(name, a)
			return false
		}
		// storeArray is not used, deliberately: it asks
		// CompoundElementsGoThroughTheAttribute, which is a question about a
		// *write*, and this is not one. Both fields answer yes in the one
		// dialect that folds here, so routing through it would pass every
		// test and make one field answer for two.
		r.arraysPut(name, r.foldedElems(name, r.arraysAt(name)))
	case CompoundAttributeReplacesItWithAScalar:
		if !r.attrHas(name, attrInteger) {
			// A case letter changes no kind, so there is nothing to replace
			// the compound with. Measured in the one dialect that answers
			// this way: the array keeps its length and its elements.
			return false
		}
		r.compoundBecomesAScalar(name)
		return true
	}
	return false
}

// foldAssocElems folds every element of a keyed table in place, under its own
// key. Written out rather than routed through setAssocElem for the reason
// compoundMeetingAnAttribute gives: that path asks the write question.
func (r *Runner) foldAssocElems(name string, a AssocArray) {
	for k, v := range a {
		folded, ok := r.attributeFolded(name, v.scalar())
		if !ok {
			// The evaluation failed and has said so; the table is left as it
			// stands rather than half rewritten.
			return
		}
		// The stored table is owned before each write and read again,
		// because the fold runs arithmetic and a subshell cloned during it
		// would share the table taken before the loop. See sharedtable.go.
		if r.assocShare != nil {
			r.ownAssocs()
			if stored, ok := r.assocsLookup(r.throughNameref(name)); ok {
				a = stored
			}
		}
		a[k] = Scalar(folded)
	}
}

// compoundBecomesAScalar discards a compound value so the declaration can
// bring the name into being afresh as a scalar of the declared type.
//
// Nothing is stored here, which is the whole of why it is right: the value
// the name comes back holding is whatever a *fresh* declaration of it would
// leave, and that is DeclaredNameWithoutValueIsEmpty's to answer. The dialect
// that replaces answers that question yes, so the name comes back holding the
// empty string read through the integer attribute — 0. Measured, and it is 0
// for `(7 8)`, `(x y)` and `(0x10 9)` alike, so it is a fresh name and not a
// fold of anything the array held.
//
// The caller returns straight into those branches, so this only has to clear
// what stands in their way.
func (r *Runner) compoundBecomesAScalar(name string) {
	r.arraysDel(name)
	r.dropAssocTable(name)
	r.varsDel(name)
}

// rereadStandingValue applies an attribute a declaration has just added to the
// value the name was already holding, where the dialect says it reaches back.
//
// The two answers **both lose something**, which is why it is a field rather
// than a rule. A shell that re-reads destroys text: `FOO=bar; typeset -i FOO`
// evaluates `bar` as an expression, an unset name is 0, and 0 is what the name
// holds afterwards — measured in ksh93u+ and zsh 5.9.2, from a file and
// through `-c`, and in every zsh emulation. A shell that does not leaves a
// name declared integer holding text that is not a number — measured in bash
// 5.3.15, bash as `sh` and bash 3.2.57, which all still read `bar`. Neither
// reading keeps both promises.
//
// One question over every attribute that has something to say about a value:
// the shells that re-read `-i` fold `-u` and `-l` on the spot too — `d=MiXeD;
// typeset -u d` is MIXED in ksh93 and zsh and MiXeD in bash — and the shell
// that does not, does not. So the letters share an answer rather than each
// having one.
//
// Asked only where the two readings differ. An attribute with nothing to say
// about a value — `-x`, `-r`, `-a` — folds to itself and never gets here, and
// neither does a value the fold leaves alone, so `a=7; typeset -i a` needs no
// dialect.
//
// Not an assignment, which is why attributeFolded is called rather than
// setVarAs: a readonly name is re-read rather than refused, measured `typeset
// -r r=1; typeset -i r` as 1 at status 0. A scalar only — zsh keeps an array's
// elements as they are under both case letters, measured `a b` from `arr=(a
// b); typeset -u arr`, where ksh93 folds them; that divergence is recorded and
// not modeled.
// The result says whether the name was *started over* rather than read back:
// one of the three compound answers discards the value so that the
// declaration continues as though the name had been holding nothing, which is
// the caller's business and not this function's.
func (r *Runner) rereadStandingValue(name string) (startedOver bool) {
	if r.compoundNameHolds(name) && r.foldsElements(name) {
		// A compound value is a question of its own, with three answers
		// where the scalar one has two — see compoundMeetingAnAttribute. It
		// stands ahead of the scalar read rather than inside it because an
		// array keeps its first element in the scalar table, so a scalar
		// re-read here would quietly rewrite a copy nothing reads back and
		// leave the elements as they were.
		//
		// Asked only where one of the three letters that says something
		// about a value has arrived. Without one, all three answers are
		// "nothing happens" — so a bare `typeset -A m` must not be made to
		// ask, and it was: `markAssoc` puts the empty table there before
		// this runs, so every declaration of a table reached the question.
		//
		// The letters are foldsElements', the ones an element *write* goes
		// through, and not declaresAType's three: the float letters and the
		// width letters reach a standing array's elements on arrival exactly
		// as `-i` does. Measured on ksh93u+ 2012-08-01, `a=(1 2); typeset
		// -F2 a` lists `(1.00 2.00)` and `n=(abcd efgh); typeset -L3 n`
		// lists `(abc efg)`, where both were left as written here (#7651).
		return r.compoundMeetingAnAttribute(name)
	}
	// The value the name holds, wherever it is being held. A name the script
	// never assigned is still holding what it was started with, and reading
	// only the table skipped exactly that: `INHERITED=bar sh -c 'typeset -i
	// INHERITED; echo "[$INHERITED]"'` is `[0]` in zsh 5.9.2 and was `[bar]`
	// here, because the name lives in the inherited environment until
	// something writes it. Found by a mutant: dropping the `ok` guard changed
	// nothing any test could see, which is what said the guard was standing
	// in front of a case nothing reached.
	v, ok := r.varsLookup(name)
	if !ok {
		if v, ok = r.inheritedValue(name); !ok {
			// An exported name with no value anywhere. A compound value has
			// already been answered above, so there is nothing left here for
			// a scalar re-read to say anything about.
			return false
		}
	}
	if !r.attributeWouldChange(name, v) {
		return false
	}
	if !r.ask(r.sem().AttributeRereadsTheValueItFinds,
		"an attribute re-reading the value the name already holds") {
		return false
	}
	if rec, held := r.storedFloatRecord(name, v); held {
		// The name is holding a *number* and the letter that just arrived
		// says how to write it, so the new rendering is made from the number
		// and not from the old rendering's characters. attributeFolded is
		// the wrong door for this one case: it reads what it is handed, which
		// is right for an assignment — measured, `typeset -F1
		// f=3.14159265358979; f=3.1` really does leave 3.1 behind — and
		// wrong for a re-read, where nothing was assigned at all.
		//
		// **One shell keeps the number across a change of *precision* and
		// not across a change of *letter***, and that is
		// FloatLetterChangeRereadsTheRendering rather than a rule here. The
		// letter the rendering was made with travels with it, because a
		// declaration that changes one has already written the new letter
		// down by the time this runs — so the record is the only copy of the
		// old one left.
		//
		// The axis is asked here and not at the top, because the two
		// readings are the same everywhere else: a precision change, a
		// re-declaration of the same letter, and a name whose characters are
		// all there is each give one answer.
		if rec.exponent == r.floatIsExponent(name) ||
			!r.ask(r.sem().FloatLetterChangeRereadsTheRendering,
				"a change of float letter re-reading the rendering") {
			if text, ok := r.floatFormatted(name, rec.value); ok {
				r.varsPut(name, text)
				r.rememberStoredFloat(name, text, rec.value)
			}
			return false
		}
		// The other reading falls through to attributeFolded below, which
		// reads the characters the name is holding — so a `-F1` rendering of
		// `3.1` really is three tenths once the `E` letter arrives.
		//
		// The record goes first, and it has to: attributeFolded reads the
		// number behind a rendering where it has one, which is what carries
		// an infinity through a store (#4662), and here that is exactly the
		// number this reading says is gone. Leaving it behind made
		// `typeset -F3 g; (( g = 1.0/3 )); typeset -E17 g` write every digit
		// where this shell writes `0.333`.
		r.forgetStoredFloat(name)
	}
	if folded, ok := r.attributeFolded(name, v); ok {
		r.varsPut(name, folded)
	}
	return false
}

// attributeWouldChange reports whether re-reading a value through the name's
// attributes could give anything other than the value itself — the only case
// the two readings differ in, and so the only case worth a dialect.
//
// It has to answer **without evaluating**, because evaluating is exactly what
// the shell that does not re-read never does, and this engine's evaluation
// complains out loud. `FOO=08; typeset -i FOO` is the shape that proves it:
// the expression is a bad octal digit and the complaint ends the command,
// where bash reads `08` back with nothing said at all. Folding first to find
// out whether to ask made the question's own answer conditional on the
// dialect's, in the one direction that is loud.
//
// So the integer half asks a narrower question than the fold does: is this
// text already the canonical decimal spelling of itself? That is the one shape
// an integer attribute leaves alone, and anything else — `08`, `+7`, `3+4`,
// `bar`, an empty string — reads differently under the two shells whether it
// evaluates or not.
func (r *Runner) attributeWouldChange(name, value string) bool {
	if _, ok := r.floatPrecision[name]; ok {
		// The cheap half, the same shape the integer letter's is: a value
		// already written at the name's precision is one the fold would
		// return unchanged, and anything else — a plain `5`, a based
		// `16#FF`, a word that is no number at all — is not. Deliberately
		// not floatValue, which would run the arithmetic reader for a
		// question that only asks whether to bother, and which complains
		// where this must only answer.
		//
		// The number the name is *holding* comes first, because that is what
		// the re-read would write: a `-E3` name holding 3.14159265358979
		// renders as the eight characters `3.14e+00`, and what a later `-F`
		// asks is whether the *number* would come out differently — not
		// whether those characters would. Reading them back instead is what
		// made `float -E3 f; float -F f` write `3.140` where zsh writes
		// `3.142` (#4475).
		v, ok := r.storedFloatValue(name, value)
		if !ok {
			f, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return true
			}
			v = f
		}
		// The rendering may itself refuse — a dialect that spells the `E`
		// letter and has not said what it means — and an unanswered axis is
		// not "the value would not change": the caller has to reach the
		// refusal rather than skip past it.
		text, ok := r.floatFormatted(name, v)
		if !ok || text != value {
			return true
		}
	}
	if r.attrHas(name, attrInteger) {
		n, err := strconv.Atoi(value)
		if err != nil || itoa(n) != value {
			return true
		}
	}
	if _, ok := r.fieldWidth[name]; ok && !r.caseFoldsOnRead() &&
		r.widthPadded(name, value) != value {
		// A width the name already carries, in the column that stores the
		// presentation: a declaration naming a different letter or a
		// different number re-presents what the name is holding. Measured
		// 2026-09-18 on ksh93u+ — `typeset -R 4 v=ab; typeset -L 4 v` reads
		// `ab  `, and `typeset -L 4 e=ab; typeset -L 6 e` reads `ab    ` —
		// while the same second line naming what the name already has
		// answers the value back and asks no dialect at all.
		return true
	}
	if r.caseFoldsOnRead() {
		// The case letters cannot change what is *stored* in this shell —
		// they act on every read instead — so there is nothing here for them
		// to say. Without this the two callers ask their dialect a question
		// whose answer can only be "store the value you already have". See
		// Semantics.CaseAttributeFoldsWhenRead.
		return false
	}
	switch {
	case r.attrHas(name, attrLower):
		return strings.ToLower(value) != value
	case r.attrHas(name, attrUpper):
		return strings.ToUpper(value) != value
	case r.capitalized[name]:
		return r.capitalCase(value) != value
	}
	return false
}

// declaredNameHolds reports whether the name already has something to lose:
// a scalar, either array, or a value it was born with in the environment.
// A name `unset` took away holds nothing, however many attributes survive it.
func (r *Runner) declaredNameHolds(name string) bool {
	if r.attrHas(name, attrRemoved) {
		return false
	}
	if _, ok := r.assocsLookup(name); ok {
		return true
	}
	if _, ok := r.arraysLookup(name); ok {
		return true
	}
	if _, ok := r.varsLookup(name); ok {
		return true
	}
	if r.DynamicParameter(name) {
		// A **produced** parameter holds something too, and the stored
		// tables above are exactly where it is not. Measured 2026-09-28 on
		// zsh 5.9.2 under `-f` from a script file, each name referred to
		// once first so that it is there to be listed:
		//
		//	typeset funcstack      funcstack=(  )
		//	typeset aliases        aliases=( [run-help]=man … )
		//	typeset mapfile        mapfile=( [f1]='' … )
		//	typeset EPOCHSECONDS   EPOCHSECONDS=1790573781
		//
		// Without this a valueless declaration naming one of them wrote
		// nothing at all, where the reference writes the row (#5000).
		return true
	}
	_, ok := r.inheritedValue(name)
	return ok
}

// localExportAttribute answers whether the local a declaration just took
// inherits the export attribute of the name it shadows.
//
// The question is only there when the shadowed name is exported and a scope
// was actually taken; explicit says the declaration named the attribute
// itself, which answers it outright. Taking the attribute off is a change to
// a record the scope has to put back, so it is saved the way the value is.
func (r *Runner) localExportAttribute(name string, explicit bool) {
	if explicit {
		return
	}
	if len(r.scopes) == 0 {
		return
	}
	sc := r.scopes[len(r.scopes)-1]
	if !sc.shadowsValue(name) {
		// No scope was taken — a declaration at the top level, or one this
		// dialect gives no scope to — so there is no local to export.
		return
	}
	if !r.isExported(name) {
		// Nothing to inherit, and so nothing to disagree about.
		return
	}
	if r.ask(r.sem().LocalInheritsTheExportAttribute,
		"a local declaration inheriting the export attribute of the name it shadows") {
		return
	}
	if r.unspecified {
		return
	}
	if !sc.holds(recExported, name) {
		on, spoken := r.exportedLookup(name)
		sc.saveExport(name, on, spoken)
	}
	r.exportedPut(name, false)
}

// shadowedExport remembers what an exported name held when a declaration took
// a scope in front of it.
//
// The shadowed binding does not stop being exported for having something
// standing in front of it, so a command is told its value for as long as the
// declaration has none of its own: the shell reads `${FOO-UNSET}` as unset
// inside the function and a child is still handed `FOO=bar`. Measured on both
// halves — an exported name and one that arrived in the environment — and on
// two levels, where what a child is told is the *caller's* local rather than
// the global behind it.
//
// Told what the name was rather than asking, because the attributes on this
// very declaration have been applied by the time a scope exists to record
// into: `FOO=bar; f() { local -x FOO; }` would otherwise read its own `-x`
// as the shadowed name's and hand a child a value no shell hands it. Which is
// the difference the measurement turns on — an exported name shadowed by a
// valueless declaration reaches a child, and an unexported one does not,
// whatever the declaration says about the local's own attribute. `+x` is the
// proof that it is the shadowed binding speaking and not the local: it takes
// the attribute off the local outright, and the child is still told the outer
// value.
//
// Reached only where a local carries the attribute of the name it shadows at
// all. The shell that answers LocalInheritsTheExportAttribute no tells a
// child nothing under that name, and it tells it nothing here either — a
// valueless declaration of an exported name is that same question and not a
// second one. The axis is read rather than asked because the declaration
// above has just asked it, and asking twice would report an unanswered one
// twice.
//
// Not written once per scope: a second declaration of the same name hides
// whatever the first one left, and the value that goes to a child is the one
// that was just taken away rather than the one the scope will put back.
func (r *Runner) shadowedExport(name string, exported bool) {
	if !exported || len(r.scopes) == 0 {
		return
	}
	if r.sem().LocalInheritsTheExportAttribute != Yes {
		return
	}
	sc := r.scopes[len(r.scopes)-1]
	if !sc.shadowsValue(name) {
		// No scope was taken — a declaration at the top level, or one this
		// dialect gives no scope to — so nothing is standing in front of
		// anything.
		return
	}
	value, ok := r.varsLookup(name)
	if !ok {
		if value, ok = r.inheritedValue(name); !ok {
			// Exported with no value anywhere — `export FOO` and nothing
			// more — and an exported name with no value reaches no child in
			// any shell measured.
			return
		}
	}
	sc.saveExportedShadow(name, value)
}

// hideVar takes a name out of view entirely — the tables and the environment
// fallback alike — so `${name-UNSET}` fires its default. The caller's shadow
// is what brings the outer value back.
func (r *Runner) hideVar(name string) {
	r.varsDel(name)
	r.attrSet(name, attrRemoved)
}

// declarationShadowRefused reports whether a declaration of a frozen name is
// refused, having said so and having decided what the refusal costs.
//
// Asked before the shadow, because the two answers are about whether the
// shadow happens at all — see Semantics.DeclarationMayShadowAReadonly. Where
// the shadow is allowed the attribute travels with the value and this reports
// nothing; where it is not, the refusal is the one an assignment to a frozen
// name already makes, in the declaration's form so that the builtin's name
// reaches the sentence.
//
// One gate for `local` and for `typeset`/`declare` alike, because bash refuses
// all of their spellings identically and zsh takes all of them. `local` used
// to reach the refusal only through the assignment, which got three separate
// things wrong: the valueless form met no check at all and shadowed the frozen
// name in silence, the message lost the builtin's name, and the failure
// abandoned the rest of the function where bash runs it (#1159).
func (r *Runner) declarationShadowRefused(name string) bool {
	if len(r.scopes) == 0 || !r.attrHas(name, attrReadonly) {
		// Not a declaration into a scope, or nothing frozen to shadow.
		// Assigning to a frozen name at top level is the ordinary refusal
		// and is not this question.
		return false
	}
	if sc := r.scopes[len(r.scopes)-1]; sc != nil {
		if sc.shadowsValue(name) {
			// The running scope already made this cell, so there is nothing
			// left to shadow: this is a second declaration of the function's
			// own local, and it is no more a shadow than the same line at the
			// top level is. Refusing it here made an attribute letter
			// unreachable on a name the function had frozen itself.
			//
			// Measured 2026-09-24 on bash 5.3.20 — a local reference frozen
			// and then given `+n`, which is the one letter that is about the
			// *reference* rather than about the value it guards:
			//
			//	declare -r -n v; declare +n v      at the top level
			//	f(){ declare -r -n v; declare +n v; }
			//
			// Both take it at 0 and both leave `declare -r v`. This shell
			// took the first and refused the second, which is the scope
			// deciding a question that is not about scope. The store is a
			// separate road and still refuses: a declaration carrying a
			// *value* for a frozen local is refused as it always was (#4178).
			return false
		}
	}
	if r.ask(r.sem().DeclarationMayShadowAReadonly, "a declaration shadowing a readonly name") {
		return false
	}
	if r.unspecified {
		return true
	}
	if _, enclosing := r.enclosingShadowOf(name); enclosing {
		// The freeze is a *calling* function's, held by a binding that
		// call's own declaration put there — which the check above cannot
		// see, because it reads the attribute off the name. A second
		// question, asked only here, and the column that refuses a frozen
		// shadow at all still splits on it. See
		// Semantics.DeclarationMayShadowAnEnclosingScopesReadonly.
		if r.ask(r.sem().DeclarationMayShadowAnEnclosingScopesReadonly,
			"a declaration shadowing a freeze a calling function's own declaration holds") {
			return false
		}
		if r.unspecified {
			return true
		}
	}
	return r.refuseReadonly(name, assignedByDeclaration)
}

// shadowTypeset is shadow for `typeset`, which unlike `local` does not always
// get a scope to declare into.
//
// ksh93 is the reason: only a function defined with the `function` word has
// one, and in a POSIX-style function the assignment is ordinary and reaches
// the caller. The axis is asked only when the two answers differ — inside a
// keyword-defined function they do not, so that case needs no dialect.
//
// The result reports whether this call is what took the scope's copy — see
// shadow, and declareEmpty, which is the one caller that needs to know.
func (r *Runner) shadowTypeset(name string) (fresh, redeclared bool) {
	if !r.typesetDeclaresALocalHere() || r.dottedNameIsDeclaredWhereItsParentIs(name) {
		// No binding is made, so whatever the name holds it is holding
		// already — the same answer the no-scope case gives and for the same
		// reason.
		return false, true
	}
	r.optindCursorMadeHere = false
	if name == "OPTIND" && r.optindKeptThroughDeclarations {
		return r.shadowOptindAsTheCursor()
	}
	return r.shadow(name)
}

// typesetDeclaresALocalHere reports whether `typeset` running now declares a
// local, which is shadowTypeset's question asked on its own: there is a scope,
// and the dialect does not keep that scope for `function`-form bodies, or this
// one is one. An assignment prefix in front of the declaration asks it too, so
// that it lands where the declaration's own locals land — see
// interp/prefixdeclarationlocal.go.
func (r *Runner) typesetDeclaresALocalHere() bool {
	if len(r.scopes) == 0 {
		return false
	}
	return r.scopes[len(r.scopes)-1].keyword ||
		!r.ask(r.sem().TypesetLocalNeedsKeywordFunction, "`typeset` needing a keyword-defined function to declare a local")
}

// shadow saves a name in the innermost scope so the function's exit puts it
// back, which is what makes a declaration local.
//
// The first result reports whether the copy was taken *here*: with it, the
// cell the declaration is about to write is new and holds nothing, whatever
// the outer name held. A second declaration of the same name in the same
// scope finds the copy already made and is writing over a cell that is its
// own.
//
// The second reports whether the binding this declaration writes is one it is
// **not** making — a redeclaration — which used to be read straight off the
// first as `!fresh`.
// They part over one of the shell's own ties: `typeset PATH` displaces `path`
// with it, so a `typeset path` after it finds the copy made — the cell is not
// fresh, and measurably so, since it is still holding what the mirror put
// there — while nothing has declared `path`. Measured 2026-09-27 on zsh
// 5.9.2 under `-f` from a script file:
//
//	f(){ typeset PATH=/x; typeset path; print "n=$#path [$path]" }
//	                                        n=1 [/x]   — the value stands
//	f(){ typeset path; print "n=$#path" }   n=0        — a fresh cell
//
// So the *value* side wants the first answer and the listing wants the
// second: a valueless declaration writes a held name back only over a
// binding it is not making, and the reference writes nothing for the pair
// above where this shell wrote `path=( ” )` (#4890).
//
// With no scope at all there is no binding to make and nothing to mirror, so
// every declaration there is over a standing name: the second answer is true,
// which is what it has always been as `!fresh`. That branch is reachable and
// measured rather than reasoned — `local` is the one word that gets here
// without a scope, and `local v; local v` at the top level writes `v=”` in
// the reference, as does `v=hi; local v`.
func (r *Runner) shadow(name string) (fresh, redeclared bool) {
	if len(r.scopes) == 0 {
		return false, true
	}
	sc := r.scopes[len(r.scopes)-1]
	if r.declaringPrivate {
		// The word in front of this declaration makes bindings the functions
		// this call invokes read straight past. Recorded here rather than at
		// the word for the reason DeclaringPrivateName gives: this is the
		// one place a declaration makes its binding, so a name that arrives
		// as `-A m`, as an operand with a subscript, or as the second of
		// three on one line is marked by having been declared rather than by
		// being worked out a second time.
		//
		// Outside the freshness check below, because a second declaration of
		// a name this call already shadowed is still a declaration of it:
		// `private v=1; local v=2` leaves the binding private in the shell
		// this models, measured — `${(t)v}` is `scalar-local-hide-special`
		// after both lines. See interp/privatescope.go.
		r.privateShadowTaken(sc, name)
	}
	// A declaration naming this name directly, which is what says the cell is
	// this call's own rather than a tie partner's. Outside the freshness
	// check below for the reason the private mark above is: the mirror may
	// have displaced the cell already, and a later `typeset path` on its own
	// line is still a local declaration of `path`. See flagTieMirrorOnly.
	rec := sc.recordFor(name)
	overAMirror := rec.holds(flagTieMirrorOnly)
	rec.has &^= flagTieMirrorOnly
	if !rec.holds(recValue) {
		fresh = true
		// A live assignment prefix is holding this name, so the value the
		// cell below displaces is the prefix's and the declaration is taking
		// it into a scope of its own. Recorded before anything is saved, so
		// the declaration's own attributes reach the new cell rather than the
		// outer one. See Runner.prefixEntryShadowed.
		fromPrefix, tookThePrefixEntry := r.prefixEntryShadowed(name)
		old, existed := r.varsLookup(name)
		rec.put(recValue, existed)
		rec.value = old
		rec.put(recRemovedBefore, r.attrHas(name, attrRemoved))
		// The frozen attribute is displaced with the value, in the dialect
		// that lets a declaration shadow one — the caller checked the axis
		// before getting here. Saved so the outer name is frozen again on
		// return: a function that thawed a readonly for good would be a hole
		// in the whole point of the attribute.
		//
		// Recorded whether or not there was a freeze, because the same entry
		// is what takes back a freeze this *call* adds — see
		// recSavedReadonly. The delete below is unconditional for the same
		// reason there is no `if` around it: a name with nothing recorded is
		// a delete of a key that is not there.
		rec.put(recSavedReadonly, r.attrHas(name, attrReadonly))
		if !r.freezeSurvivesAShadow(name) {
			r.attrClear(name, attrReadonly)
		}
		// And the hide-in-scope attribute, for the same reason and with the
		// same two jobs: the outer name gets back what it carried, and an
		// attribute this call added or removed goes away with the call.
		// Recorded whether or not there was one, so absent means this scope
		// never shadowed the name — see recSavedHideInScope.
		rec.put(recSavedHideInScope, r.attrHas(name, attrHideInScope))
		// And whether *this* shadow is a hidden one, which is a different
		// question from the attribute being saved above: what governs the
		// shadow is what the binding it displaced carried, and the fresh
		// binding carries nothing unless the declaration writes `-h`.
		// Measured — `typeset -h v=1` is `scalar-hide` and a plain `local v`
		// inside a function is `scalar-local`, with no `hide` in the word.
		// So the answer is recorded here and the attribute comes off with
		// every other one; shadowIsHidden is what reads it back.
		hidden := r.shadowIsHidden(name)
		rec.put(recHiddenShadow, hidden)
		r.attrClear(name, attrHideInScope)
		plain := r.localOfTheProducerIsPlain(name)
		if plain {
			r.drawForAPlainLocal(name)
		}
		if hidden || plain {
			// And the producer, which is what makes the shadow an ordinary
			// parameter rather than a second view of the shell's own: the
			// cell this declaration is about to write is where the value
			// comes from now (#2586). After freezeSurvivesAShadow above,
			// which asked the outer binding's question and has been answered.
			r.suspendProducer(sc, name)
		}
		// And the rest of the attributes, taken off for the same reason the
		// frozen one is: the cell this declaration writes is a fresh binding
		// and carries nothing the outer name carried. Recorded whether or
		// not there were any, so the entry can put back "none" as well as
		// take back one this call added — see localattributes.go.
		rec.has |= recAttrs
		rec.attrs = r.captureAttributes(name)
		r.dropNameAttributes(name)
		// And the export attribute, which is an attribute like every other
		// one above and was the one this list did not have. Not taken off
		// here — whether a local inherits it is a dialect's answer and
		// localExportAttribute asks it — but *recorded*, so that whatever
		// the declaration then does to the record goes away with the call.
		//
		// Without the record, `-x` written on a declaration inside a
		// function wrote a global fact. Measured 2026-09-15 against bash
		// 5.3.20, bash 3.2 and ksh93, all three of which answer that the
		// attribute is the local's and lasts as long as the call:
		//
		//	f(){ declare -x A=1; }; f; declare -p A     A: not found, 1
		//	A=outer; f(){ declare -x A=1; }; f          A reaches a child
		//	export B=o; f(){ declare +x B; }; f         B reaches none
		//
		// The first left `declare -p` answering 0 for a name that does not
		// exist. The other two are the worse half: a function's own
		// declaration decided what the *caller's* variable put in a child's
		// environment, in both directions, long after the call returned.
		//
		// The dialect that reads `-x` as `-g` never arrives here — the
		// letter takes no shadow there, which is what the letter means — so
		// this is inert for it and its own answer is unchanged.
		if !rec.holds(recExported) {
			on, spoken := r.exportedLookup(name)
			rec.put(recExported, spoken)
			rec.exportedOn = on
		}
		// And what a produced parameter was last assigned, which is a store
		// of its own: a declaration that shadowed Vars alone left the message
		// to the producer standing, so the local's value went on being read
		// after the call had returned. See recAssigned.
		assigned, spoken := r.assigned[name]
		rec.put(recAssigned, spoken)
		rec.assigned = assigned
		delete(r.assigned, name)
		sc.made |= freshShadowRecords
		if tookThePrefixEntry {
			// The cell is the prefix's now, so what this scope gives back on
			// return is what the *prefix* would have given back and not the
			// prefix's own value — which is the state saved before the
			// command applied it. Written over the entries above rather than
			// instead of them, so every other attribute is still the outer
			// name's. See Runner.prefixEntryShadowed.
			r.scopeTakesOverThePrefixEntry(sc, name, fromPrefix)
		}
		if name == "OPTIND" {
			// And the half of the `getopts` position that is not a
			// parameter. Here rather than beside the builtin because this is
			// what *makes* a name local, and the cursor is local exactly when
			// the number is — see shadowGetoptsCursor.
			r.shadowGetoptsCursor(sc)
		}
		if r.memberNamesInUse && isMemberParent(name) {
			// And the names *under* this one, which a declaration displaces
			// with it: a compound variable's members are ordinary names
			// spelled with a dot, so shadowing the bare name alone left them
			// in the caller's scope for the body to write. See
			// compoundlocal.go, and the gate that keeps it inert in the four
			// dialects with no such spelling.
			r.shadowCompoundNamespace(sc, name)
		}
	}
	// Arrays live in a table of their own, so a name has to be saved from
	// both. Saving only the scalar left `f() { local a; a=(x y); }` writing a
	// global array: `local` shadowed nothing an array assignment then wrote
	// to, and the value outlived the function.
	if !rec.holds(recArray) {
		old, existed := r.arraysLookup(name)
		// Copied rather than kept: an Array is a map, so saving the value
		// would save a reference to the very table the function is about to
		// write into, and putting it back would put back the changes.
		if existed {
			old = old.clone()
		}
		rec.put(recArray, existed)
		rec.array = old
	}
	// And a third table for the associative kind, for the same reason as the
	// second — and here the *attribute* is what is being shadowed as much as
	// the value: `typeset -A m` in a function must not leave the caller's
	// `m` reading its subscripts as strings.
	if !rec.holds(recAssoc) {
		old, existed := r.assocsLookup(name)
		if existed {
			old = old.clone()
		}
		rec.put(recAssoc, existed)
		rec.assoc = old
	}
	// And how the shadowed table came to be, which travels with the two
	// above: a local declaration marks the name declared-only, and the
	// caller's own table must not inherit that when the call unwinds. Taken
	// once per name per scope.
	if !rec.holds(recDeclaredOnlyBefore) {
		rec.put(recDeclaredOnlyBefore, r.attrHas(name, attrDeclaredOnlyCompound))
		rec.setFlag(flagHeldAnElementBefore, r.attrHas(name, attrHeldAnElement))
		rec.setFlag(flagScalarHeldBefore, r.attrHas(name, attrScalarUnderTheArrayLetter))
		sc.made |= compoundShadowRecords
		// And the local starts with no record of having held an element.
		// Measured 2026-10-03 on ksh93u+, `typeset -a x; x[0]=p; unset
		// 'x[0]'; function f { typeset -a x; typeset -p x; }; f` lists
		// `typeset -a x`, where reading the caller's record wrote `([0]=)`;
		// and `x=/q` on that local lists `typeset -a x=/q` (#5643). A local
		// that keeps the outer value takes it back from the save — see
		// Runner.restoreTheOuterBinding. The caller's
		// scalarHeldUnderTheArrayLetter needs no clearing: the local's first
		// write either sets it or clears it, and nothing reads it before.
		r.attrClear(name, attrHeldAnElement)
	}
	// And the other half of a tie the shell made for itself, which is one
	// value under two names and so cannot have one of them saved alone. See
	// tielocal.go.
	r.shadowTiedHalf(name)
	// A copy that was already here and that nothing but the partner's mirror
	// had put there is not a redeclaration: this is the first declaration of
	// *this* name, even though the cell is not fresh.
	return fresh, !fresh && !overAMirror
}

// declarationUtilities are the commands whose `name=value` arguments are
// assignments rather than ordinary words.
//
// The list is the core's: `export` and `readonly` are POSIX, and `local` and
// `typeset` are here because every shell in the panel that has them treats
// them the same way. A dialect adds its own names with SetDeclaring — bash and
// zsh add `declare` — because the rule has to follow the name into the shell
// that has it and must not apply in the shell that does not, where the same
// word is an ordinary command.
var declarationUtilities = map[string]bool{
	"export": true, "readonly": true, "local": true, "typeset": true,
}

// SetDeclaring makes a command's `name=value` arguments expand as assignments.
func (r *Runner) SetDeclaring(name string) {
	if r.declaring == nil {
		r.declaring = map[string]bool{}
	}
	r.declaring[name] = true
}

func (r *Runner) declares(name string) bool {
	return declarationUtilities[name] || r.declaring[name]
}

// assignNameSplit finds the `=` that ends a declaration operand's name and
// answers where it is: the span it lives in and its offset within that span.
//
// The name has to be literal: `$x=1` is not an assignment in any shell, and
// neither is `"a"=1`. Only what the word says before any expansion counts.
//
// A subscript is part of the name, which is what keeps `typeset a[1]=v` off
// the pattern path: measured with a file literally named `a1=v` on disk, all
// six columns still assign the element and none of them matches the file, so
// the operand is an assignment there as much as `n=3` is. Reading only span
// zero could not see it — `a[$i]=v` reaches this as three spans, and the `=`
// that ends the name is in the last of them.
//
// The plain half of declarationNameSplit, which is where the walk and the
// rules it enforces are written down. An **appending** operand is the other
// half and is appendNameSplit: the two cannot be one predicate, because
// assignNameSplit is shared with keywordPromotable — see there.
func (r *Runner) assignNameSplit(w *syntax.Word) (span, off int, ok bool) {
	span, off, appends, ok := r.declarationNameSplit(w)
	return span, off, ok && !appends
}

// declarationNameSplit finds the `=` that ends a declaration operand's name,
// answers where it is — the span it lives in and its offset within that span
// — and whether the character in front of it was the append operator's `+`.
//
// Only an unquoted literal `=` counts, and only one outside the brackets: the
// subscript is part of the name, so `a[k=1]=v` is the element `k=1` of `a`
// rather than a name of `a[k`. Depth is tracked rather than assumed, because
// a subscript is an expression and an expression may index another array.
//
// Everything that is not an unquoted literal is allowed only inside the
// brackets. That is what still refuses `$x=1` and `"a"=1` while taking
// `a[$i]=v` and `m["k"]=v`, which is the split every shell in the panel makes.
//
// The `+` is taken only immediately in front of the `=` and only once, so
// `a[1]+=v` and `x+=v` are appends while `a+b=v`, `x++=v` and `a[1]+x=v` are
// not names at all. It is reported rather than folded into the name because
// the two readings have different callers and a different axis: see
// appendNameSplit.
func (r *Runner) declarationNameSplit(w *syntax.Word) (span, off int, appends, ok bool) {
	if w == nil || len(w.Spans) == 0 {
		return 0, 0, false, false
	}
	head := w.Spans[0]
	if head.Kind != syntax.Literal || head.Quoting != syntax.Unquoted {
		return 0, 0, false, false
	}
	// The walk below answers yes only at an unquoted literal `=`, so a word
	// holding none is answered no before the walk. simpleCommand asks this of
	// every word after the first, and on a line of option names, file names or
	// plain arguments the byte-at-a-time walk was a measurable share of the
	// command (#6423); a byte search over each literal is not.
	if !holdsAnUnquotedLiteralEquals(w) {
		return 0, 0, false, false
	}
	// The name is taken as slices of the spans rather than a byte at a time:
	// it is asked of every operand of every declaration, and building it by
	// concatenation allocated once per character (#5873). Within a span the
	// name's bytes are one run, since nothing after a `[`, a `+` or an `=` at
	// the top level can add to it, so run marks where this span's part began
	// and it is added whole when the run ends.
	depth, closed, plus, name := 0, false, false, ""
	for i, s := range w.Spans {
		if s.Kind != syntax.Literal || s.Quoting != syntax.Unquoted {
			if depth == 0 {
				return 0, 0, false, false
			}
			continue
		}
		run := -1
		for j := 0; j < len(s.Value); j++ {
			c := s.Value[j]
			if run >= 0 && (depth > 0 || c == '[' || c == ']' || c == '+' || c == '=') {
				name += s.Value[run:j]
				run = -1
			}
			if depth == 0 && plus && c != '=' {
				// The `+` is the operator only where the `=` follows it.
				// `x+y=v` is a name that is not one and `x++=v` is nothing
				// in any column, so the word goes back to being ordinary.
				return 0, 0, false, false
			}
			switch {
			case c == '[':
				if depth == 0 && closed {
					// One subscript and no more: `a[1][2]=v` is not a name
					// this engine knows, and neither is `a[1]x=v`, so the
					// word goes back to being an ordinary operand.
					return 0, 0, false, false
				}
				depth++
			case c == ']':
				if depth > 0 {
					depth--
					closed = depth == 0
				}
			case c == '+' && depth == 0:
				plus = true
			case c == '=' && depth == 0:
				// The one name test, and it is enough for the bracket as
				// well: nothing is added to `name` once a subscript has
				// closed, so the text judged here is exactly the text in
				// front of the `[`. A second test there could only refuse
				// what this one refuses — `[1]=v` and `a-b[1]=v` both arrive
				// with the same `name` either way — which is why there is
				// not one.
				if !isPlainName(name) && !r.isLocaleName(name) {
					return 0, 0, false, false
				}
				return i, j, plus, true
			default:
				if depth == 0 {
					if closed {
						return 0, 0, false, false
					}
					if run < 0 {
						run = j
					}
				}
			}
		}
		if run >= 0 {
			name += s.Value[run:]
		}
	}
	return 0, 0, false, false
}

// holdsAnUnquotedLiteralEquals reports whether any unquoted literal span of
// the word holds an `=`, the one byte declarationNameSplit can end a name at.
func holdsAnUnquotedLiteralEquals(w *syntax.Word) bool {
	for i := range w.Spans {
		s := &w.Spans[i]
		if s.Kind == syntax.Literal && s.Quoting == syntax.Unquoted && strings.IndexByte(s.Value, '=') >= 0 {
			return true
		}
	}
	return false
}

// expandAssignArg expands `name=value` given to a declaration utility,
// expanding the value as an assignment's and the name as the name it is.
//
// The name half is expanded rather than taken as written because a subscript
// may hold one — `typeset a[$i]=v` names an element every shell in the panel
// works out first — and it is expanded as an assignment's *value* is, so the
// brackets are never a pattern and the text is never split.
func (r *Runner) expandAssignArg(w *syntax.Word) string {
	i, j, ok := r.assignNameSplit(w)
	if !ok {
		// An appending operand, `x+=v`, whose name assignNameSplit refuses
		// and appendNameSplit takes. The `+` stays on the name half, which
		// is what the utility reads the operator off.
		i, j, ok = r.appendNameSplit(w)
	}
	if !ok {
		// Never, from either caller: both asked one of those two questions.
		return r.expandAssignValue(w)
	}
	if i == 0 && j+1 == len(w.Spans[0].Value) && len(w.Spans) == 2 && w.Spans[0].Quoting == syntax.Unquoted {
		// `name=$v` and `name=$1`, which is most valued operands there are:
		// the `=` ends the first span and the value is one expansion. Built
		// as below, the value is an empty literal and that expansion, which
		// is two words of allocation and the full road for a read of one
		// parameter. Without the empty literal it is the one span
		// plainParamValue answers — and that is all expandAssignValue would
		// have done with it, since the tilde, colon-tilde and `=cmd` passes
		// it makes first rewrite unquoted literals and there are none. A
		// word on the stack rather than the copy, so asking is free when the
		// answer is no.
		if head := w.Spans[0].Value[:j]; isPlainName(head) {
			one := syntax.Word{Spans: w.Spans[1:]}
			if v, ok := r.plainParamValue(&one); ok {
				return head + "=" + v
			}
		}
	}
	value := *w
	// Made at its full length in one allocation: the literal from the `=` on,
	// then the spans after it.
	value.Spans = make([]syntax.Span, 1+len(w.Spans)-(i+1))
	value.Spans[0] = syntax.Span{
		Kind: syntax.Literal, Value: w.Spans[i].Value[j+1:],
		Quoting: w.Spans[i].Quoting, Pos: w.Spans[i].Pos,
	}
	copy(value.Spans[1:], w.Spans[i+1:])
	if head := w.Spans[0].Value[:j]; i == 0 && w.Spans[0].Quoting == syntax.Unquoted && isPlainName(head) {
		// A bare name, which is nearly every operand there is: a literal
		// identifier expands to itself, so the copy of the word the
		// expansion below would be handed is two allocations an operand
		// for nothing. Pinned by the declaration's allocation bound in each
		// dialect's localcost_test.go rather than by any output, which is
		// why it was once removed as a branch no mutation could kill.
		return head + "=" + r.expandAssignValue(&value)
	}
	name := *w
	name.Spans = append(append([]syntax.Span{}, w.Spans[:i]...), syntax.Span{
		Kind: syntax.Literal, Value: w.Spans[i].Value[:j],
		Quoting: w.Spans[i].Quoting, Pos: w.Spans[i].Pos,
	})
	return r.expandAssignName(&name) + "=" + r.expandAssignValue(&value)
}

// expandAssignName expands the name half of a declaration's operand.
//
// As an assignment's value is expanded — never split, never matched against
// the filesystem — because a subscript may hold an expansion and everything
// else in the name half is literal by the time it gets here. A fast path for
// the wholly literal name was written first and then removed: it could not be
// told from this, since a literal word expands to itself, so it was a branch
// no mutation could kill.
func (r *Runner) expandAssignName(w *syntax.Word) string {
	return r.expandAssignValue(w)
}

// declarationCarriesAnArrayLiteral reports whether this operand's value is an
// array literal the command machinery is holding aside — `typeset a=(x y)`,
// where the parser hands the builtin the bare name and lands the parentheses
// through Runner.assignOperands.
//
// The declaration is *not* valueless, which is the whole of what this is for.
// The loop reads `hasValue` off a `name=value` word, so an array literal reads
// as nothing there and the name went to declareEmpty — a store of the empty
// string, to a name the very next step assigns an array to. Harmless while
// nothing refused it, and two sentences the moment something did:
// `readonly q; typeset -g q=(b)` wrote `read-only variable: q` once for the
// empty this branch stored and once for the array the operand landed (#2250).
//
// Every other reader of the same fact already spells it this way beside
// hasValue — see compoundKindChanged and typeLetterOverAnArrayLiteralRefused
// — so this is that condition given a name rather than a new rule.
func (r *Runner) declarationCarriesAnArrayLiteral(name string) bool {
	return r.literalOperands[name]
}

// functionDefinitionLine is the line a function's definition begins on, for
// the listing that reports where a function came from.
//
// The tree already carries it, so this is a reading rather than a record: a
// definition the parser read knows its own position, and one a builtin made
// from text was parsed too. Measured on bash 5.3.15, 2026-09-13, with a blank
// first line in the file: `g` defined on line 2 answers 2, so it is the
// definition's own line and not the line the file was sourced from.
func (r *Runner) functionDefinitionLine(name string, fn *syntax.FuncDecl) int {
	if fn == nil {
		return 0
	}
	if text, ok := r.undefinedFunction(name); ok && text != "" {
		// A body that has not been read yet has no position worth naming;
		// the placeholder is the shell's own text. One is what a listing
		// under this option is least likely to be asked about, and zero is
		// what the shell that has the option writes for a function it has
		// no line for.
		return 0
	}
	return int(fn.Pos().Line)
}

// functionDefinitionFile is the file a function was defined in, for the same
// listing.
//
// Runner.funcOrigins is the record and it is already kept for every route that
// defines one. The fallback is the shell's own name, which is measured rather
// than chosen: a function defined in a `-c` string or on standard input is
// reported by bash 5.3.15 against the shell's own path, and a function from a
// script names that script exactly as the invocation spelled it — `./s.sh`
// and `s.sh` are two answers to the same question there.
//
// Not Runner.functionOrigin, which answers the neighboring question for a
// different shell and has a different answer for standard input: that one
// reports *no* origin there, because the sentence it feeds leaves the clause
// off entirely. Folding the two would make one of them wrong.
func (r *Runner) functionDefinitionFile(name string) string {
	if file := r.functionFile(name); file != "" {
		return file
	}
	return r.name()
}

// numericTypeLetterCompany reports whether a declaration wrote the integer
// letter and the **exponent** float letter both.
//
// Read off the letters as written rather than off the flags, because the
// flags are where the parse has already discarded the loser: `-iE` leaves
// f.float false and `-Ei` leaves both set, so a test on the flags would
// answer the two orders differently where the shell that refuses them does
// not.
//
// `F` is deliberately not here, and that is measured rather than an
// oversight. The refusal is the `E` letter's alone: measured 2026-09-14 on
// ksh93u+ 2012-08-01, `typeset -iE 3 a=1.5` and `typeset -Ei 3 a=1.5` are
// both typeset's usage block at 2, where `typeset -iF 3 a=1.5`,
// `typeset -Fi 3 a=1.5` and `typeset -i -F 3 a=1.5` all declare a float and
// list `typeset -F 3 a=1.500`. Reading the pair as "the integer letter and
// *a* float letter" was right for the only float letter that column had
// when the axis was written, and refuses a line it runs now that it has two
// (#2419).
//
// Which letter wins where the pair *is* taken is the parse's and not this
// function's, and it is the same answer either way round: the same run has
// `typeset -EF 3 a=1.5` and `-FE 3 a=1.5` both listing `typeset -E 3 a=1.5`,
// so the exponent letter wins over the other two wherever it stands.
func numericTypeLetterCompany(f declareFlags) bool {
	return strings.ContainsRune(f.letters, 'i') && strings.ContainsRune(f.letters, 'E')
}

// declarationRefusalNamesTheOperand reports whether a refusal a declaration
// reaches **through a reference** is spoken of under the name the script
// wrote rather than the one it landed on.
//
// The redirect itself is not in question — the freeze that refuses is the
// *target's*, and the row that says so is the one where the **reference** is
// the frozen one: measured 2026-09-18 on bash 5.3.20, `u=1; declare -rn s=u;
// declare s=9` writes 9 into `u` at 0, so a frozen reference is walked
// straight past. Only the name in the sentence moves.
//
// And only for a declaration carrying a **value**, which is the pair that
// makes it a rule rather than a wording table. With `u=1; readonly u;
// declare -n s=u`, measured the same day, `env -i` with a scratch HOME, from
// a file:
//
//	declare -i s      declare: u: readonly variable   the target
//	declare s=9       declare: s: readonly variable   the reference
//	declare -i s=9    declare: s: readonly variable   the reference
//	declare -a s=9    declare: s: readonly variable   the reference
//	declare s+=9      declare: s: readonly variable   the reference
//	u=9               u: readonly variable            the target
//	s=9               u: readonly variable            the target
//	export s=9        u: readonly variable            the target
//	readonly s=9      u: readonly variable            the target
//	local s=9         local: u: readonly variable     the target
//
// So it is the `declare`/`typeset` word and the value together; every
// neighbor names the cell the write would have landed in. Every row is status
// 1 in both shells and no write happens in either, so the name is the whole
// of the difference.
//
// Asked only where a declaration with a value really redirected through a
// reference, so a dialect without references never meets it. ksh93 spells one
// and answers the other way — `typeset s=9` through a reference to a frozen
// `u` is `u: is read only` there — which is what makes this a field.
func (r *Runner) declarationRefusalNamesTheOperand() bool {
	return r.ask(r.sem().DeclarationThroughAReferenceNamesTheOperand,
		"a declaration's refusal through a reference naming the operand")
}

// namerefLetterIsDropped reports whether an `n` letter beside `a` or `A` is
// ignored rather than refused.
//
// Measured 2026-09-17 on bash 5.3.20, `env -i` with a scratch HOME, from a
// file — the split is the binding and not the builtin's name:
//
//	declare -an t         at the top level      the array, silently, at 0
//	typeset -an t         at the top level      the same
//	declare -na t=v       at the top level      declare -a t=([0]="v")
//	f(){ declare -g -an d; }    global by -g    the array, silently, at 0
//	f(){ declare -an d; }       local           `d: reference variable cannot
//	f(){ local -an l; }         local            be an array` at 1
//	f(){ typeset -an t; }       local            the same
//
// So a declaration that makes a **local** binding refuses the pair, which is
// what this shell did everywhere, and one that makes a global binding keeps
// the array and drops the reference. The name still ends up carrying the
// array attribute in both columns; what differs is the complaint and the
// status, and — where a value was given — whether it is stored.
//
// Core rather than an axis: bash is the only shell on the panel that spells
// both letters. ksh93 has `nameref` and no `-n`, and its `typeset -an` is its
// usage block at 2.
func (r *Runner) namerefLetterIsDropped(df declareFlags) bool {
	if !df.array && !df.assoc {
		return false
	}
	// A local binding is what refuses: inside a function, and not sent to the
	// global table by `-g`.
	return df.global || len(r.scopes) == 0
}

// operandIsAPlainWord reports whether a declaration operand's value is one
// plain word. An array literal is not one, whether written or read back from
// inside quotes in a dialect that does that (`x="(1 2)"`). A quoted
// word that only looks like a literal is a plain word where the dialect does
// not read it back: ksh93u+ answers `typeset -a x="(a b)"` with the scalar
// `x='(a b)'` (#5630).
func (r *Runner) operandIsAPlainWord(name string) bool {
	return !r.literalOperands[name] && !r.rereadingAQuotedLiteral
}

// arrayLetterMakesTheWordAName reports whether an option word whose `a` letter
// has more written behind it is not an option word at all but the first
// operand, which the operand check then refuses as the name it is not.
//
// Measured 2026-10-03 on ksh93u+ 2012-08-01, `-c`, each line ending the
// script at 1 since `typeset` is special there:
//
//	typeset -aU q=(1 2)    typeset: -aU: invalid variable name
//	typeset -ai q=(1 2)    typeset: -ai: invalid variable name
//	typeset -iaU q         typeset: -iaU: invalid variable name — the
//	                       letters in front of the `a` go with it
//	typeset -aL 3 q=(1 2)  typeset: -aL: invalid variable name
//	typeset -a1 q          typeset: -a1: invalid variable name
//	typeset -ia q=(1 2)    typeset -a -i q=(1 2), 0 — the `a` written last
//	typeset -ra q          0
//	typeset -a -U q        -U: unknown option — a word of its own is read
//
// bash 5.3.20 and zsh 5.9.2 read `-ai` as the two letters. Asked only where
// the word is a minus word with something behind its `a`, so `-a`, `-ia` and
// every word without the letter reach no question.
func (r *Runner) arrayLetterMakesTheWordAName(word string) bool {
	if len(word) < 3 || word[0] != '-' {
		return false
	}
	at := strings.IndexByte(word[1:], 'a')
	if at < 0 || at+2 >= len(word) {
		return false
	}
	if strings.IndexFunc(word[1:at+1], func(c rune) bool { return c >= '0' && c <= '9' }) >= 0 {
		// A number in front of the letter belongs to the letter it rode on,
		// which is a different shape and not measured here.
		return false
	}
	return r.ask(r.sem().ArrayLetterMakesItsWordAName, "an option word carrying more behind its `a` read as a name")
}

// plusLettersSelectNothing is a listing's letters with every letter written
// under a plus taken out, where the dialect says such a letter selects
// nothing. f is returned unchanged where no letter carries a plus, which is
// the only place the question is asked.
//
// Measured 2026-10-03 with `qa=1; export qb=2; typeset -i qc=3` and the
// listing filtered to those names:
//
//	                 bash 5.3.20            zsh 5.9.2   ksh93u+
//	typeset +x       qa=1 qb=2 qc=3         qb          qb
//	typeset +xi      qa=1 qb=2 qc=3         qb qc
//	typeset +x -i    declare -i qc="3"      qb qc       (nothing)
//	typeset -x       declare -x qb="2"
//
// So in bash a plus letter does not select at all — every one measured, `+i`
// `+r` `+a` `+A` `+l` `+u` `+n` `+t` `+I` and `+c`, writes the bare listing
// — and the minus letters beside it select exactly as they would alone.
// zsh and ksh93 read the plus letter as a filter, and disagree about how it
// combines with a minus one; that is not this question.
func (r *Runner) plusLettersSelectNothing(name string, f declareFlags) declareFlags {
	if !strings.ContainsRune(f.letterSigns, '+') {
		return f
	}
	if r.ask(r.sem().PlusLetterSelectsAListing, "a plus-signed letter selecting what a listing writes") {
		return f
	}
	if r.unspecified {
		return f
	}
	// The print letter is kept under either sign: it says how the listing is
	// written, not which names are in it, and `typeset +p` and `typeset +x
	// +p` are both `-p`'s whole listing there.
	var minus strings.Builder
	i := 0
	for _, c := range f.letters {
		if c == 'p' || (i < len(f.letterSigns) && f.letterSigns[i] == '-') {
			minus.WriteRune(c)
		}
		i++
	}
	if minus.Len() == 0 {
		return declareFlags{}
	}
	known := r.sem().DeclareOptions
	if known == "" {
		known = declareOptionLetters
	}
	_, g, code := r.parseDeclareFlags(name, []string{"-" + minus.String()}, known)
	if code != 0 {
		return f
	}
	return g
}

// functionLineUnderBothSigns settles a line that wrote a function letter
// under both signs, in the dialect where a plus takes the function attribute
// off rather than asking for names. done reports that the line has been
// answered here; otherwise f has been settled for the reading below.
//
// The rule there is not the last sign. Measured 2026-10-03 on bash 5.3.20,
// with `f` defined:
//
//	typeset -f +f f      silent, 0     typeset -f +f    f's body
//	typeset +f -f f      silent, 0     typeset +f -f    f's body
//	typeset -f +f -f f   silent, 0     typeset +f -f +f f's body
//	typeset +F -f f      silent, 0     typeset -F +f    declare -f f
//	                                   typeset -f +F    declare -f f
//
// So with operands a plus anywhere makes the line the silent removal, and
// without them a minus anywhere makes it the function listing — the names
// wherever an `F` was written at all, the bodies otherwise.
func (r *Runner) functionLineUnderBothSigns(args []string, f *declareFlags) (int, bool) {
	if !f.functionPlus || !f.functionMinus {
		return 0, false
	}
	if r.ask(r.sem().FunctionNamesUnderPlus, "`typeset +f` naming its functions") {
		return 0, false
	}
	if r.unspecified {
		return r.status, true
	}
	if len(args) > 0 {
		return 0, true
	}
	f.functionOff, f.funcNamesOff = false, false
	return 0, false
}

// signAloneListingCarriesAttributeWords asks whether a declaration written
// with nothing but a sign lists its names with their attribute words.
//
// Measured 2026-10-03 with `qa=1; typeset -i qb=2; typeset -x qc=3`:
//
//	             typeset -                     typeset +
//	zsh 5.9.2    qa=1  integer qb=2  qc=3      qa  integer qb  qc
//	ksh93u+      qa=1  qb=2  qc=3              qa  qb  qc
//
// and ksh93's minus listing is its `set` listing row for row — `qa='a b'`,
// `qd=(1 2)`, `qe=([k]=v)` in both. Its bare `typeset` is a third listing
// again, the attributed names alone (`integer qb`, `export qc`), which is
// why the minus has to be told apart from the bare word. See
// Semantics.SignAloneListingCarriesAttributeWords.
func (r *Runner) signAloneListingCarriesAttributeWords() bool {
	return r.ask(r.sem().SignAloneListingCarriesAttributeWords,
		"a sign written alone listing its names with their attribute words")
}

// optionWordsHoldLetter reports whether c is among the letters of the option
// words at the front of words, up to the first operand or `--`.
func optionWordsHoldLetter(words []string, c rune) bool {
	for _, w := range words {
		if w == "--" || len(w) < 2 || (w[0] != '-' && w[0] != '+') {
			return false
		}
		if strings.ContainsRune(w[1:], c) {
			return true
		}
	}
	return false
}
