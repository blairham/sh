// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "slices"

// A declaration operand that makes a local over a name that has nothing to
// shadow.
//
// `local a b c`, `local a=$1`, and `typeset a b c` or `declare a=$1` wherever
// those declare a local: most of what a function declares is an ordinary
// name with no letters on the line and nothing standing under it — no value,
// no attribute, no entry in any table of the shell's. The full road asks about
// twenty-five questions of every operand anyway — a kind fixed on the name, a
// private scope, a reference to follow, a freeze to refuse or keep, a hidden
// shadow, a tie to mirror, the export to inherit, the compound to drop, each
// letter's attribute — and the shadow itself reads and clears a dozen
// attributes and tables to save what turns out to be nothing. Every one of
// them answers "nothing to do", and that was most of the ~600 ns each name
// cost in zsh against about 70 in zsh 5.9.2 (#6373).
//
// shadowsNothing settles every one of those questions before anything is
// written, and takeAnEmptyShadow then writes what Runner.shadow writes when
// each of its reads finds nothing: the same records, each saying "there was
// none". The store is the full road's own — setVarAs for a value, under the
// form that road's store uses, and declareEmpty for none — so what a
// declaration stores is not decided here at all. The scope's return is
// untouched: restoreShadowedName reads the records as it reads any others.
//
// Two roads reach it, and the route is one for both: biLocal, and
// declareNames where typesetDeclaresALocalHere says the line makes locals —
// a `function`-form body in ksh93, any function in bash and zsh. A second
// copy of these conditions for the second road is exactly what would drift,
// so each road asks only its own line-level question (plainLocalLine,
// plainTypesetLine) and the per-operand one is shared.
//
// The conditions are the full road's own facts, asked through the helpers that
// road asks them through where one exists: storesPlainly for every question
// the store asks, Runner.shadowIsHidden for the hidden shadow, bornWith for
// the environment, the payload tables captureAttributes reads. That is also
// the hazard: a question added to the full road tomorrow is not asked here.
// TestAnEmptyShadowAnswersAsTheFullRoadDoes and
// TestAnEmptyTypesetShadowAnswersAsTheFullRoadDoes stand against it: each runs
// declarations over every state the route must either answer as the full road
// does or leave to it, with the route on and off, and requires the same
// output. The records written are shadow's own by construction, since both
// write the named sets freshShadowRecords and compoundShadowRecords.

// emptyShadowShortcut switches the route on. A variable so a test can run the
// same script with the full road answering every operand.
var emptyShadowShortcut = true

// plainLocalLine reports whether a `local` line may take the route at all:
// no letters, a scope to declare into, and nothing the line or the runner is
// in the middle of that makes a binding anything but ordinary. Asked once a
// line; shadowsNothing asks the rest of each operand.
func (r *Runner) plainLocalLine(f *declareFlags) bool {
	// The private word marks every binding it makes (privateShadowTaken), and
	// a dialect whose locals start as the outer binding answers the store
	// from what stands outside — see localinherit.go.
	return emptyShadowShortcut && (*f == (declareFlags{}) || onlyTheIntegerLetter(f)) && len(r.scopes) > 0 &&
		!r.declaringPrivate && !r.LocalInheritsTheOuterValue()
}

// onlyTheIntegerLetter reports whether f is a line whose one letter is `-i`
// with no base — `local -i a b`, `typeset -i a`, or `integer a b`, which is the
// same line with the letter decided by the word (biInteger) — and nothing else.
//
// Such a line's valueless operands over nothing take the route as well, with
// the attribute landing through applyAttributes exactly as the full road lands
// it (see declareOverNothing). It is the second most common declaration a
// real zsh configuration makes: a highlighter declares sixteen integers a
// call, and on the full road each cost about three times a plain local's
// (#6423). An operand with a value takes it too: the attribute is on the
// name before setVarAs stores the value, so the value is evaluated as an
// expression there exactly as the full road evaluates it, refusals included —
// TestAnEmptyIntegerShadowAnswersAsTheFullRoadDoes runs both roads over
// valued operands that are sums, self-references, bases, substitutions and
// refusals, under errexit too.
func onlyTheIntegerLetter(f *declareFlags) bool {
	if !f.integer || f.letters != "i" || f.letterSigns != "-" {
		return false
	}
	g := *f
	g.integer, g.letters, g.letterSigns, g.wordSigns, g.added = false, "", "", "", false
	return g == (declareFlags{})
}

// onlyTheContainerLetter reports whether f is a line whose one letter is `-a`
// or `-A` and nothing else — `local -a a b`, `local -A m`.
//
// Such a line's valueless operands over nothing take the route on `local`
// alone (plainContainerLocalLine), with the container landing through
// markDeclaredCompound exactly as biLocal's full road lands it (see
// declareOverNothing). A highlighter declares a dozen of them a call, and on
// the full road a two-name `local -a` cost about five plain names (#6423).
func onlyTheContainerLetter(f *declareFlags) bool {
	g := *f
	switch {
	case f.array && !f.assoc && f.letters == "a":
		g.array = false
	case f.assoc && !f.array && f.letters == "A":
		g.assoc = false
	default:
		return false
	}
	if f.letterSigns != "-" {
		return false
	}
	g.letters, g.letterSigns, g.wordSigns, g.added = "", "", "", false
	return g == (declareFlags{})
}

// plainContainerLocalLine is plainLocalLine for a `local` line carrying only
// the one container letter onlyTheContainerLetter accepts. It is asked by
// biLocal's full road alone: declareNames lands a container through steps of
// its own (the export letter's container, an unaimed reference), which the
// route does not take, so a `typeset -a` line stays on that road.
func (r *Runner) plainContainerLocalLine(f *declareFlags) bool {
	return onlyTheContainerLetter(f) && r.plainLocalLine(&declareFlags{})
}

// plainTypesetLine is plainLocalLine for a line declareNames runs — `typeset`,
// `declare` — which makes locals only where typesetDeclaresALocalHere says it
// does: never at the top level, never under `-g` (a letter, which
// plainLocalLine already refuses), and in ksh93 only in a `function`-form
// body, where a POSIX-form `f()` assigns the caller's name instead.
//
// Asked only where the dialect has answered the axis that question may ask.
// The full road asks it per operand, at the shadow; asked here for a dialect
// that left it open, the report would come out ahead of the line's own
// refusals and then a second time beside the full road's.
func (r *Runner) plainTypesetLine(f *declareFlags) bool {
	return r.plainLocalLine(f) && r.sem().TypesetLocalNeedsKeywordFunction != Unspecified &&
		r.typesetDeclaresALocalHere()
}

// shadowsNothing reports whether a declaration of name in sc on a line
// plainLocalLine accepted is one whose every question answers "nothing to
// do": an ordinary name holding nothing, carrying nothing, in no table of the
// shell's, and not yet shadowed by this scope. It writes nothing, so a no
// leaves the operand to the full road exactly as it found it.
func (r *Runner) shadowsNothing(sc *scope, name string) bool {
	return r.plainShadow(sc, name) == shadowsNothingAtAll
}

// plainShadowKind is what a declaration on a line plainLocalLine accepted
// would shadow, where the route may take it at all.
type plainShadowKind uint8

const (
	// shadowsSomething leaves the operand to the full road.
	shadowsSomething plainShadowKind = iota
	// shadowsNothingAtAll is a name with nothing standing under it.
	shadowsNothingAtAll
	// shadowsAPlainScalar is a name holding a scalar value and nothing else:
	// no slot but the scalar, no attribute but the declared-empty mark.
	shadowsAPlainScalar
)

// plainShadow answers shadowsNothing's questions, and one more: whether a
// name that does hold something holds only a plain scalar, which Runner.shadow
// saves and takes off with every other question answering "nothing to do"
// (see declareOverAPlainScalar). It writes nothing, so shadowsSomething leaves
// the operand to the full road exactly as it found it.
func (r *Runner) plainShadow(sc *scope, name string) plainShadowKind {
	// Every question the store asks of the name and of what the runner is in
	// the middle of — an identifier, none of the names the store treats
	// specially, no registered guard, refusal, writer, tie or fixed kind, no
	// reference anywhere, no float or width record. The registered names are
	// also every name a kind letter, the private scope, the tie and the
	// value refusal ask about, so those four gates answer no for it as well.
	// The cell may carry the declared-empty mark, which a cell holding
	// nothing never does, since a cell with an attribute is a live one.
	if !r.storesPlainly(name, plainStoreClears) {
		return shadowsSomething
	}
	// Nothing standing under the name: no value of any kind, no producer,
	// and no attribute — the freeze, the export record, `unset`'s removal,
	// the hide letter and the compound records all live in the cell. Or a
	// scalar and nothing else, which storesPlainly has just limited to the
	// declared-empty mark among the attributes. A cell holding the mark and
	// no value is left to the full road: no state reaches it that the test
	// can show, so the route does not claim it.
	kind := shadowsNothingAtAll
	if c := r.cell(name); c != nil && c.live() {
		if c.has != slotScalar || !plainScalarShadowShortcut {
			return shadowsSomething
		}
		kind = shadowsAPlainScalar
	}
	// Not shadowed by this scope already, for any reason: a second
	// declaration is not fresh, and a record a tie's mirror or an `unset`
	// left is the full road's to read.
	if rec := sc.record(name); rec != nil && rec.has != 0 {
		return shadowsSomething
	}
	// Not in the environment either, which is a value the cell does not
	// hold and the export attribute a local may inherit (Runner.isExported).
	if _, born := r.bornWith(name); born {
		return shadowsSomething
	}
	// The payload tables captureAttributes reads that storesPlainly does
	// not, and what a produced parameter was last assigned.
	if _, ok := r.integerBaseOf(name); ok {
		return shadowsSomething
	}
	if keyedIn(r.floatExact, name) || keyedIn(r.caseListing, name) || keyedIn(r.assigned, name) {
		return shadowsSomething
	}
	// An array literal for the name on this line, a local that keeps the
	// outer value, and a frozen name in restricted mode, each a road of its
	// own.
	if flagIn(r.literalOperands, name) || r.keepsOuterMarked(name) || (r.restricted && r.restrictedFrozen[name]) {
		return shadowsSomething
	}
	// A live assignment prefix holding the name, whose entry the shadow
	// takes over (Runner.prefixEntryShadowed), and a compound's members,
	// which the shadow displaces with it (shadowCompoundNamespace).
	if slices.Contains(r.prefixHeldNames, name) || slices.Contains(r.functionPrefixNames, name) ||
		(r.memberNamesInUse && isMemberParent(name)) {
		return shadowsSomething
	}
	// A shadow over a name an enclosing scope hid is a hidden one, which
	// suspends a producer and is recorded as such.
	if r.shadowIsHidden(name) {
		return shadowsSomething
	}
	return kind
}

// plainScalarShadowShortcut switches on the half of the route that takes an
// operand over a plain scalar. A variable so a test can run the same script
// with that half answered by the full road and the rest of the route left on.
var plainScalarShadowShortcut = true

// declareOverAPlainScalar is declareOverNothing for an operand plainShadow
// found over a plain scalar: Runner.shadow itself rather than the empty
// shadow, since there is a value and a declared-empty mark to save and take
// off, and then the same store.
//
// What the route skips is the full road's line setup and its per-operand
// gates, and those are inert here for the reason they are inert over nothing:
// every one of them asks about a letter the line does not carry, a table
// plainShadow found the name absent from, or an attribute the cell does not
// hold — no freeze, no export, no hide letter, no reference, no fixed kind.
// The one thing the outer binding has that a name over nothing has not is its
// value and the declared-empty mark, and shadow is the full road's own step
// for saving both; after it the name carries no attribute, as a name over
// nothing does, so the store that follows is the one declareOverNothing
// makes. The return is the full road's, reading the records shadow wrote.
//
// A highlighter's nested functions declare the names their caller declared —
// `__start`, `__style`, `REPLY` — and each of those, and every operand after
// it on the line, went to the full road (#6423).
func (r *Runner) declareOverAPlainScalar(name, value string, hasValue bool, f *declareFlags, asked lettersAsked,
	form assignForm,
) {
	r.plainScalarShadows++
	r.shadow(name)
	if f.integer {
		// The one letter onlyTheIntegerLetter lets a line carry, landed after
		// the shadow and ahead of the store, as declareOverNothing lands it.
		r.applyAttributes(name, f)
	}
	if hasValue {
		r.setVarAs(name, value, form)
		return
	}
	born := r.nothingStandsUnder(name, true)
	r.declareEmpty(name, true, f.export || f.readonly, asked.any, f.leavesAnAttribute(),
		f.inherit || r.LocalInheritsTheOuterValue(), false)
	r.markADeclaredNameForAllexport(name, born, true)
}

// takeAnEmptyShadow is Runner.shadow for a name shadowsNothing accepted: the
// records shadow writes when there is nothing to save, each holding "there was
// none".
func (sc *scope) takeAnEmptyShadow(name string) {
	rec := sc.recordFor(name)
	*rec = shadowRecord{name: name, has: freshShadowRecords | compoundShadowRecords}
	sc.made |= freshShadowRecords | compoundShadowRecords
}

// declareOverNothing is the rest of the full road for an operand
// shadowsNothing accepted: the shadow, and the store the road makes once every
// question has answered no. The store is the road's own call in both cases,
// and form is the one that road's store passes: biLocal's is setVar's,
// declareNames' is assignedByDeclaration.
func (r *Runner) declareOverNothing(sc *scope, name, value string, hasValue bool, f *declareFlags, asked lettersAsked,
	form assignForm,
) {
	r.emptyShadows++
	sc.takeAnEmptyShadow(name)
	if f.integer || f.array || f.assoc {
		// The one letter onlyTheIntegerLetter or onlyTheContainerLetter lets
		// a line carry, landed after the shadow and ahead of the store,
		// which is where the full road lands its letters.
		r.applyAttributes(name, f)
	}
	if (f.array || f.assoc) && !r.markDeclaredCompound(name, true, f, hasValue) {
		// The container, through the full road's own mark and in its place:
		// after the attributes and ahead of the store. Over a name holding
		// nothing, with one letter, it refuses nothing and asks no dialect —
		// but where it did refuse, the full road's answer is the operand
		// refused and the line going on.
		r.assignFailed = true
		return
	}
	if hasValue {
		r.setVarAs(name, value, form)
		return
	}
	born := r.nothingStandsUnder(name, true)
	// Read rather than asked: an axis left open is declareEmpty's to ask, once.
	if (f.array || f.assoc) && r.sem().DeclaredNameWithoutValueIsEmpty == Yes {
		r.declareAnEmptyContainerView(name)
		r.markADeclaredNameForAllexport(name, born, true)
		return
	}
	r.declareEmpty(name, true, f.export || f.readonly, asked.any, f.leavesAnAttribute(),
		f.inherit || r.LocalInheritsTheOuterValue(), false)
	r.markADeclaredNameForAllexport(name, born, true)
}

// declareAnEmptyContainerView is declareEmpty for a valueless container
// operand declareOverNothing has just made, in a dialect where a declared name
// without a value holds the empty string: the empty view stored, and the mark
// that a declaration and not an assignment put it there.
//
// declareEmpty's own plain branch cannot take it, because storesPlainly
// refuses a cell holding an array or a table — and that is the one thing about
// this name that differs from a fresh scalar. So every container line took the
// full store, setVarAs with assignedAsTheCompoundView, and paid about thirty
// questions a name to learn what shadowsNothing had already settled before the
// container was made: no reference, freeze, refusal, discipline, guard, action,
// writer, producer, tie, fold, width, selected frame or member namespace, and
// none of the names the store treats specially. What the container adds
// changes none of those answers. The compound view form is the one
// scalarOverCompound returns false for at once; attributeFolded passes the
// empty string through unchanged when the name carries no integer, float,
// case or width attribute, and the line's one letter is the container's; and
// the declared-empty mark the store clears is the one set straight after.
//
// The branches of declareEmpty in front of the store answer no here as well:
// the name is fresh, carries no export or readonly letter, keeps no outer
// value (plainLocalLine and shadowsNothing refuse both), and is no half of a
// tie. A container line in zsh declares about a dozen of these a call, and the
// full store was about a fifth of what each cost (#6423).
// TestAContainerLineAnswersAsTheFullRoadDoes runs both roads over it.
func (r *Runner) declareAnEmptyContainerView(name string) {
	r.releaseEnvCopy(name)
	r.varsPut(name, "")
	r.attrSet(name, attrDeclaredEmpty)
}

// emptyShadowReturnsPlainly reports whether a scope's return may put name back
// through returnAnEmptyShadow: its record is the empty shadow exactly as
// takeAnEmptyShadow writes it — and as Runner.shadow writes it when every read
// found nothing — with each record saying "there was none", and the call left
// the name holding at most a scalar.
//
// A record saying "none" for every kind is a return that takes everything off
// the name: the value, every attribute — each one is either cleared outright
// or put back as the "none" that was saved — the attribute payloads, what a
// produced parameter was assigned and the export copy. A name holding none of
// the last three — kept in tables of their own — is left by that return with
// nothing but the value and the attributes to take away. Only one step reads
// the name rather than clearing it, the parameter that follows a restored
// value, and it reads it after the value and the declared-empty record have
// gone and before anything else has; returnAnEmptyShadow keeps that order.
// The array and table drops find no slot here, the tables find no entry, and
// the producer and the compound namespace are keyed on records this one does
// not have.
//
// So the return is one clear of the attributes where the full road asks a
// dozen records one at a time, which was most of the ~65 ns a name the full
// return cost (#6373). A body that filled the name with an array or a table
// leaves it to the full road, since that step reads the name between drops.
func (r *Runner) emptyShadowReturnsPlainly(rec *shadowRecord, name string) bool {
	// Each record's "none" is its bit clear, except the attributes', whose
	// answer is the set itself: a shadow over a name carrying only a bare
	// declaration saved that, and the full return puts it back.
	if !emptyShadowShortcut || rec.has != freshShadowRecords|compoundShadowRecords || rec.bits != 0 ||
		rec.attrs != (nameAttributes{}) || r.memberNamesInUse {
		return false
	}
	if c := r.cell(name); c != nil && c.has&^slotScalar != 0 {
		return false
	}
	// And none of the tables outside the cell the full return empties: the
	// attribute payloads, what a produced parameter was assigned, and the
	// copy of an export a child is still handed. A fresh local has none of
	// them, and asking is cheaper than emptying them.
	if _, ok := r.integerBaseOf(name); ok {
		return false
	}
	return !keyedIn(r.floatPrecision, name) && !keyedIn(r.floatExact, name) && !keyedIn(r.fieldWidth, name) &&
		!keyedIn(r.caseListing, name) && !keyedIn(r.nameref, name) && !keyedIn(r.assigned, name) &&
		!keyedIn(r.envCopyHeld, name)
}

// everyCellAttr is every attribute a cell holds.
const everyCellAttr cellAttrs = 1<<cellAttrCount - 1

// returnAnEmptyShadow is restoreShadowedName for a name
// emptyShadowReturnsPlainly accepted: the steps of the full return that change
// anything, with the one that reads the name in the place the full return
// reads it — the value goes and the record that a declaration gave it; the
// parameter that follows a restored value is told so; then every attribute
// goes — and the record is forgotten as the full return forgets it.
func (r *Runner) returnAnEmptyShadow(rec *shadowRecord, name string) {
	r.emptyReturns++
	r.varsDel(name)
	r.attrClear(name, attrDeclaredEmpty)
	r.ignoredNamesRestored(name)
	r.setAttrs(name, everyCellAttr, 0)
	rec.has, rec.bits = 0, 0
	rec.value, rec.array, rec.assoc, rec.attrs, rec.assigned, rec.exportedOn = "", nil, nil, nameAttributes{}, "", false
}
