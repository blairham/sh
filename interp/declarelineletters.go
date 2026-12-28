// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "strings"

// declarationLettersAnswer asks the questions about a declaration's letters
// that can take the whole line before any operand is read: which reading the
// type letter has, whether the numeric pair or the integer and width pair can
// stand together, and which reading the hide letter has. It answers where one
// of them ends the line, and declareNames returns what it answered.
//
// The questions are asked in the order declareNames asked them, and the
// unanswered-axis stop sits where it sat, between the pairs and the hide
// letter.
func (r *Runner) declarationLettersAnswer(name string, args []string, f declareFlags) (code int, answered bool) {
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
			return r.declareType(name, args, f), true
		case DeclareTypeLetterUnspecified:
			// A dialect that spells the letter and has not said which of
			// the two it means. Refused by name rather than given one
			// shell's reading, the way every unanswered axis is: a guess
			// would tie two of a script's type names together or declare a
			// scalar and an array as types.
			r.errf("%s\n", r.diag().Report(r.name(), r.line,
				r.unanswered("the `T` letter of a declaration")))
			r.status, r.unspecified = 2, true
			return r.status, true
		}
	}

	if numericTypeLetterCompany(f) &&
		r.ask(r.sem().NumericTypeLettersAreExclusive, "the integer and float letters on one declaration") {
		// The two numeric type letters cannot both stand here, and the
		// refusal is the builtin's usage block rather than a complaint about
		// either letter — measured, both orders answer the same way. See the
		// axis; the other reading lets the first letter written win, which
		// the parse has already settled by the time this is reached.
		return r.refuseWithUsage(name), true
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
		return r.refuseWithUsage(name), true
	}
	if r.unspecified {
		return r.status, true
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
			return r.status, true
		case DeclareHideValueLetterIsAnInertAttribute:
			if hideValueLetterCompany(f) {
				// The letter and the integer attribute are exclusive under
				// this reading: measured, `typeset -iH n=5` and `integer -H
				// n=5` are both the builtin's usage block at 2 with nothing
				// above it. zsh takes the pair and lists `typeset -i n`, so
				// this belongs to the reading rather than to the letter.
				return r.refuseWithUsage(name), true
			}
		}
	}
	return 0, false
}

// declarePrintLine is a declaration carrying the print letter, once the tie
// has had its turn: a listing, filtered by the letters beside it where there
// is no operand, or the operands' own listing. It always answers, as the
// branch in declareNames it came from did.
func (r *Runner) declarePrintLine(name string, args []string, f declareFlags) int {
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

// globalOperandNames is the names a `-g` line's operands are about, in the
// order they were written, for the two lifts declareNames puts around the
// line. A name carrying an array literal is recorded with the letter as it
// is read, for the operand assignment that runs after the builtin returns.
func (r *Runner) globalOperandNames(args []string) []string {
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
	return held
}
