// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"strings"

	"github.com/blairham/sh/syntax"
)

// declarationLine is what every operand of one declaration line shares: the
// name a refusal says the builtin is, the line's own status, what the line put
// back at its end, and the plain line's route. The letters are not here: each
// operand is handed them by value, for the reason declareOperand gives.
type declarationLine struct {
	complaintName string
	// status is the line's status as the operands leave it: a refused
	// name's, or the reference letter's.
	status        int
	outerRetyping string
	outerSpokenAs string
	plainScope    *scope
	plainAsked    lettersAsked
}

// declaredOperand is one operand as the steps of declareOperand hand it on:
// the name each step is about, which a step may replace, the value, and what
// the earlier steps learned about the name.
type declaredOperand struct {
	name, value       string
	hasValue, appends bool
	literal           *syntax.Assign
	// writtenGlobal is whether the letters as this operand reads them carry
	// the global letter, before the name adds it; noLetters is whether they
	// carry none, asked only of an operand that reaches its store without a
	// value.
	writtenGlobal, noLetters bool
	wasExported              bool
	fresh, redeclared        bool
	followedAReference       bool
	valueTarget              string
	slot                     ParameterKind
	held                     declarationHeld
}

// declareOperand is one operand of a declaration line, from its head to its
// store. Its steps are asked in the order declareNames' loop asked them, and
// each early stop is kept: a step that gives the operand up moves to the next
// operand, and one that ends the builtin hands back the status declareNames
// returns. Each step answers an operandStep and that status, which is read
// only beside operandEndsTheBuiltin.
//
// The line's letters f come by value, so that this operand's copies of them
// are locals: what the operand makes of them is its own, as it was in the
// loop this came out of.
func (r *Runner) declareOperand(l *declarationLine, f declareFlags, a string) (operandStep, int) {
	var o declaredOperand
	// This line's numeric letter is what evaluates the value, which is
	// the question typedValueFatal asks.
	o.name, o.value, o.hasValue, o.appends = r.typesetOperandHead(a, f)
	if !o.hasValue && f.plusBlocked && !r.literalOperands[o.name] {
		// A line carrying a plus word declares nothing for a valueless
		// operand over a name with no binding: not the letters a minus
		// word wrote, and not a record that the name exists. Measured
		// 2026-10-03 on ksh93u+, `typeset -i +x s; s=1+2` holds `1+2`
		// and `typeset -t +x s; typeset -p s` lists nothing, where both
		// lines land their letters over a name that is there, and with
		// a value (#5667).
		if _, known := r.declarationOf(o.name); !known {
			return operandDone, 0
		}
	}
	if len(r.arrayOperands) > 0 {
		// An array literal written earlier on this line, on the name this
		// operand reaches, is stored first; and a bare name is where one
		// was written. See interp/arrayoperandorder.go.
		if o.hasValue {
			base, _, _ := strings.Cut(o.name, "[")
			r.storeArrayOperandBefore(base)
		} else {
			o.literal = r.noteArrayOperandName(o.name)
		}
	}
	r.rereadingAQuotedLiteral = o.hasValue && r.operandHidesALiteral(o.name, o.value, f, false)
	if l.plainScope != nil {
		// The line has no letters, or only `-i` (onlyTheIntegerLetter), and the
		// step is the one typesetPlainLine takes: see plainline.go.
		taken, stop := r.typesetOverNothing(l.plainScope, o.name, o.value, o.hasValue, o.appends, f, l.plainAsked)
		if stop {
			return operandEndsTheBuiltin, r.status
		}
		if taken {
			return operandDone, 0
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
	o.name = r.compoundMemberThroughAReference(o.name)
	operandFlags := r.exportContainerLetterForThisOperand(o.name, f, o.hasValue)
	if r.kindLetterOverAShellParameterRefused(o.name, operandFlags) {
		// A kind letter aimed at one of the shell's own parameters, which
		// is refused before anything this operand would do and ends the
		// script. Ahead of the array-literal refusal below because the
		// two are asked of different things — that one is about this
		// line's *value* and this one about the name — and the shell
		// that has both reaches this one first: `typeset -i path=(1 2)`
		// is the special-parameter sentence there. See
		// interp/parameterkindfixed.go.
		return operandEndsTheBuiltin, r.status
	}
	if r.fixedSlotRefusesThisOperand(o.name, operandFlags) {
		// The same rule over a name a call declared **private**, whose
		// slot takes the one kind its declaration gave it — see
		// interp/privatekindfixed.go, where the grid and the ordering
		// against this line's value are.
		return operandEndsTheBuiltin, r.status
	}
	if r.typeLetterOverAnArrayLiteralRefused(o.name, operandFlags) {
		// Ahead of everything else this operand would do, because the
		// shell that refuses declares nothing: the name is not brought
		// into being, no attribute is recorded, and the script stops.
		return operandEndsTheBuiltin, r.status
	}
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	// The letters this operand is declared under, which are the line's
	// plus whatever the *name* makes of them: the export letter asks for
	// `-g` too in one dialect, and that is a question about this name's
	// scope rather than about the line. A copy per operand, because the
	// answer differs between two names on one line — `typeset -x a b`
	// where the function has already made `a` local.
	df := operandFlags
	if !df.global && r.exportLetterDeclaresAGlobal(o.name, df) {
		df.global = true
	}
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	if o.literal != nil && r.subscriptedLiteralOperandRefused(o.name, df) {
		// See Runner.subscriptedLiteralOperandRefused (#6828).
		return operandEndsTheBuiltin, r.status
	}
	if df.nameref && r.namerefNameCannotBeSubscripted(l.complaintName, o.name) {
		// **A reference is a name, and a subscript is not part of one.**
		// Refused per operand and before anything is declared: the
		// operand earns the status and the next one is still declared,
		// which is the shape every other per-operand refusal in this
		// loop takes. See Runner.namerefNameCannotBeSubscripted.
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
	}
	o.writtenGlobal = operandFlags.global
	// The steps below are handed the operand's letters by pointer, and each
	// that asks more than one question of them reads them into a local
	// first: a struct passed straight out of a pointer is copied twice per
	// call, once into a temporary and once into the call, and declareNames'
	// loop, which held the letters in a local of its own, paid for one.
	if step, code := r.operandSubscript(&o, &df); step != operandGoesOn {
		return step, code
	}
	if step, code := r.operandScope(l, &o, &df); step != operandGoesOn {
		return step, code
	}
	if step, code := r.operandAttributes(l, &o, &df); step != operandGoesOn {
		return step, code
	}
	if step, code := r.operandReference(l, &o, &df); step != operandGoesOn {
		return step, code
	}
	if !o.hasValue {
		// Asked of the letters as written, where the store asked it; here
		// because they are a local of this function and the store's own
		// question is whether the operand carries a value by then.
		o.noLetters = declarationCarriesNoLetters(operandFlags)
	}
	return r.operandStore(&o, &df)
}

// operandSubscript answers an operand that names an element: the subscript
// a parenthesized value under the array letter drops, an element given a
// value, and a subscripted operand with none.
func (r *Runner) operandSubscript(o *declaredOperand, letters *declareFlags) (operandStep, int) {
	base, subs, subscripted := r.operandSubscripts(r.inBuiltin, o.name)
	if !subscripted {
		return operandGoesOn, 0
	}
	df := *letters
	if o.hasValue && r.letterDropsTheSubscript(o.value, df) {
		// The array letter is on this very line and the value is
		// parenthesized, and there the subscript decides nothing: not
		// where the value goes, not whether it appends, and not whether
		// the value is re-read. The operand is the base name with the
		// text, which is what the branch below this one already does
		// with it. See interp/subscriptedcompound.go.
		o.name, o.appends = base, false
		return operandGoesOn, 0
	}
	sub := subs[len(subs)-1]
	if o.hasValue {
		// A parenthesized value under a subscript is the one shape
		// the re-read excludes, and one column says so before
		// storing the characters. Ahead of the store because it is
		// about the operand as written. See
		// interp/subscriptedcompound.go.
		if !df.global && r.typesetDeclaresALocalHere() && r.producedLocalRefused(base) {
			// `declare FUNCNAME[0]=x` in a function is refused as
			// the whole name is. See ProducedDeclaration.LocalIsRefused.
			return operandDone, 0
		}
		r.warnQuotedCompoundAtASubscript(base, sub, o.value, o.appends, df)
		// The operand names an element, so the attributes and the
		// scope are about `a` and the value is about `a[1]`.
		// Splitting at the `=` and handing `a[1]` to the variable
		// store made the whole line a no-op at status 0 — see
		// declareelement.go.
		r.declareElement(base, subs[:len(subs)-1], sub, o.value, o.appends, df, true)
		if r.unspecified || r.operandGaveUpTheBuiltin() {
			return operandEndsTheBuiltin, r.status
		}
		return operandDone, 0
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
	n, lettersHere, done := r.valuelessSubscriptedOperand(base, subs, df, true)
	if done {
		if r.unspecified || r.operandGaveUpTheBuiltin() {
			return operandEndsTheBuiltin, r.status
		}
		return operandDone, 0
	}
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	o.name, *letters = n, lettersHere
	return operandGoesOn, 0
}

// operandReferenceLetterOff answers the `n` letter under a plus, which is
// about the **reference** and not about what it points at — so it is
// answered ahead of the redirect in operandScope, which would otherwise
// carry the rest of the declaration off to the target of a reference this
// line is removing.
//
// And a name that is already a **reference** is not what the rest of this
// operand is about: the attributes, the value and the freeze all belong to
// what it points at. **After** the shadow, because a shadow this line has
// just taken has dropped the reference with every other attribute — so a
// fresh binding is no longer one to follow, which is what leaves `local -i s`
// over a caller's reference a declaration of the function's own `s`. See
// interp/namerefattribute.go.
func (r *Runner) operandReferenceLetterOff(o *declaredOperand, letters *declareFlags) (operandStep, int) {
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
	if o.hasValue {
		through := *letters
		through.nameref, through.namerefOff = false, false
		if target, aimed := r.namerefTarget(o.name); aimed {
			r.applyAttributes(target, through)
			r.setVarAs(target, o.value, assignedByDeclaration)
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
			r.applyAttributes(o.name, through)
			r.setVarAs(o.name, o.value, assignedByDeclaration)
		}
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		if !r.isNameref(o.name) {
			// The aim was refused and took the name with it, so
			// there is no letter left to remove and nothing for the
			// rest of this operand to declare. See
			// namerefAssignmentTarget.
			return operandDone, 0
		}
	}
	finished, consumed := r.namerefAttributeRemoved(o.name)
	if finished {
		return operandDone, 0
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
		letters.namerefOff = false
	}
	return operandGoesOn, 0
}

// operandScope asks the refusals that stand in front of the shadow, takes
// the shadow, asks whether a kind letter has untied a script's tie, answers
// the `n` letter under a plus, and then decides which cell the rest of the
// operand is about: a value a reference cannot aim, the cycle a name may stand
// in, the element a reference's value belongs to, and the target a reference
// is followed to.
func (r *Runner) operandScope(l *declarationLine, o *declaredOperand, letters *declareFlags) (operandStep, int) {
	df := *letters
	if r.exportRefusesACompound(o.name, df) {
		// The export letter over a compound, which one shell will not
		// have at all. Ahead of the shadow and of every attribute
		// because nothing about the operand is to happen: the letter
		// does not land, the value is not stored, and the script ends.
		return operandEndsTheBuiltin, r.status
	}
	// Read before the attributes are applied, because `-x` on this very
	// declaration would otherwise answer a question asked about the name
	// it shadows. See shadowedExport.
	o.wasExported = r.isExported(o.name)
	if r.restrictedDeclarationRefused(o.name, df, o.hasValue, false) {
		// A name restricted mode froze, which a local may not shadow
		// and, in one dialect, no letter may touch. Ahead of the
		// shadow check, which would let the local through. See
		// Runner.restrictedDeclarationRefused.
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
	}
	if r.declarationShadowRefused(o.name) {
		// Reported, and the next operand still declared: bash's
		// `local y=1 x=5 z=2` over a frozen `x` leaves y and z local.
		if r.unspecified || r.ctl == controlExit {
			// Unless the refusal was fatal, where there is no next
			// operand and no status of the builtin's either: falling
			// through to the `return 1` below overwrote the status the
			// fatal error had set, and dash exits 2 for one of those.
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
	}
	if !df.global && r.typesetDeclaresALocalHere() && r.producedLocalRefused(o.name) {
		// A parameter the shell keeps for itself, which a local may not
		// stand in front of. See ProducedDeclaration.LocalIsRefused.
		return operandDone, 0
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
	o.fresh, o.redeclared = false, true
	r.cyclePairOpensWith = ""
	if end, lands := r.declarationLandsOnASelfReference(o.name, df); lands {
		// The self reference at the end of the chain is what this
		// operand declares. See interp/selfrefchain.go (#8036).
		o.name, o.wasExported = end, r.isExported(end)
	}
	if !df.global {
		r.localOverACycle(o.name, df, o.hasValue, o.value)
		o.fresh, o.redeclared = r.shadowTypeset(o.name)
	}
	if r.kindLetterUntiesAScriptTie(o.name, df) {
		// A kind letter on one half of a script's tie, landing on the
		// tie's own binding: the pair comes apart and the other half
		// goes, ahead of the attributes below converting this one. A
		// fresh local over an outer tie is not that binding and answers
		// no, while a call's own tie redeclared in the call is. See
		// Runner.kindLetterUntiesAScriptTie.
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
	}
	if df.namerefOff {
		if step, code := r.operandReferenceLetterOff(o, letters); step != operandGoesOn {
			return step, code
		}
		df.namerefOff = letters.namerefOff
	}
	// From here, which cell the rest of the operand is about.
	r.refusalSpokenAs = l.outerSpokenAs
	if !df.global && r.declarationOverAnOutwardReference(o.name, o.value, df, o.hasValue, o.appends) {
		// A value that cannot aim the reference, refused before this
		// line's letters land. See
		// Runner.declarationOverAnOutwardReference.
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
	}
	if (len(r.scopes) == 0 || df.global) && !df.array && !df.assoc {
		// `declare -x a=(1)` over the cycle: the three warnings, and the
		// array takes the letter. See Runner.literalOperandOverACycle.
		r.literalOperandOverACycle(o.name)
	}
	if (len(r.scopes) == 0 || df.global) && r.declarationNamesACycle(o.name, df) {
		// Nowhere to carry a letter to: `declare -x a=1` leaves `a` the
		// reference it was and exports nothing. A value takes the
		// write's own route, which says the pair; without one the
		// operand says it. Not inside a function without `-g`, where the
		// line makes a local of its own. See Runner.declarationOverACycle.
		if o.hasValue {
			r.setVarAs(o.name, o.value, assignedByDeclaration)
		} else {
			r.declarationOverACycle(o.name, df, true)
		}
		if r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		return operandDone, 0
	}
	if (len(r.scopes) == 0 || df.global) && (df.array || df.assoc) {
		// A container letter makes the name the container instead, the
		// reference given up with the cycle's warning, and the rest of
		// the operand declares it as it would any plain name. See
		// Runner.arrayWriteOverACycle.
		r.arrayWriteOverACycle(o.name)
	}
	// Where the attributes and the value part company, which is a
	// reference aimed at an element and nothing else. Read before the
	// redirect below replaces the name, since afterwards the subscript
	// the value belongs to is gone. See Runner.referenceValueTarget.
	o.valueTarget = r.referenceValueTarget(o.name, df)
	// Whether this operand is about the name the script wrote or about
	// what a reference points at, kept for the record question below: the
	// global letter does **not** bring a reference's target into being,
	// where every other valueless declaration does. See declareEmpty's
	// leavesAnAttribute argument (#4163).
	target, follows := r.declarationFollowsTheReference(o.name, df, o.hasValue)
	if !follows {
		return operandGoesOn, 0
	}
	o.followedAReference = true
	// The refusal the redirect leads to may still be spoken of under
	// the name the script wrote, which is one column's answer and
	// only for a declaration carrying a value. Recorded before the
	// name is replaced, because that is the only place it is still
	// here. See Runner.declarationRefusalNamesTheOperand.
	if o.hasValue && r.declarationRefusalNamesTheOperand() {
		r.refusalSpokenAs = o.name
	}
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	o.name = target
	// Re-read for the redirected name, since the question it answers
	// — what the *shadowed* name carried before this line — is about
	// the cell the attributes are going to land on.
	o.wasExported = r.isExported(o.name)
	if !df.global {
		// And the binding is the target's, for the reason
		// aDeclarationThroughAReferenceIsTheTargets gives. Behind
		// the global letter, which is the one spelling that makes no
		// binding at all — `typeset -g v=4` through a reference
		// really does write the shell's own cell, in bash and here
		// alike.
		o.fresh, o.redeclared = r.declarationThroughAReferenceShadowsTheTarget(o.name, o.fresh, o.redeclared, r.shadowTypeset)
	}
	return operandGoesOn, 0
}

// operandAttributes first asks whether a frozen name may take this operand's
// letters — the exemption a numeric letter's retype is granted, or the refusal
// of a value-shaping letter over a freeze — and then lands them on the name:
// the slot a fresh local takes, the resets a value brings, the kind the line
// names, the letters themselves, the fold over standing elements, the export
// and hide a scope keeps, and the container mark. What it changes of the
// letters it writes back through letters, for the steps after it.
//
// Attributes after the shadow, and ahead of the value: `-i` changes what the
// assignment on the same line *means*, so it cannot wait until the end the
// way readonly does — `declare -r c=1` sets c and then freezes it, and
// applying both up front made the declaration refuse its own value and leave
// the name empty. What the shadow adds is the other end of the same ordering:
// it has just taken the outer name's attributes off, so these are the local's
// own and the caller gets its own back on return. Applied before it, they
// were saved as the outer name's and outlived the call (#1673).
func (r *Runner) operandAttributes(l *declarationLine, o *declaredOperand, letters *declareFlags) (operandStep, int) {
	df := *letters
	if r.numericTypeLetterRetypesFrozen(o.name, df) {
		// The whole operand is exempt and not only its assignment: a
		// valueless `typeset -gi q` over a frozen scalar re-reads the
		// standing text through applyAttributes and declareEmpty, which
		// reach setVarAs the same way the assignment below does — so a name
		// let past one of them met the refusal at the other and printed the
		// sentence anyway. Put back at the top of the next iteration.
		r.retypingFrozen = o.name
	} else {
		r.retypingFrozen = l.outerRetyping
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
		if (!df.nameref || o.appends) && r.attributeOverFrozenRefused(o.name, df, o.hasValue) {
			if r.unspecified || r.ctl == controlExit {
				return operandEndsTheBuiltin, r.status
			}
			// Reported, and the next operand still declared — the shape
			// every other per-operand refusal in this loop takes.
			r.assignFailed = true
			return operandDone, 0
		}
	}
	if df.array && o.hasValue && !o.appends && r.operandIsAPlainWord(o.name) &&
		r.ask(r.sem().ArrayLetterWithAWordDeclaresAScalar,
			"an array letter declaring a name given a plain word") {
		// The letter declares nothing the word does not: the name is a
		// scalar holding the word. See
		// Semantics.ArrayLetterWithAWordDeclaresAScalar.
		df.array, letters.array = false, false
	}
	// What this name carries before the letters land, for the operand
	// to put back if it is refused: a refusal bash reports leaves the
	// name exactly as it found it. Read here rather than at the top of
	// the operand because `name` is the redirected one by now — the cell
	// the attributes are about to reach is the cell that has to go back.
	// See declarationtakenback.go.
	// A fresh local of one of the shell's own slots takes the slot's
	// kind, as `local` does. See Runner.localSlotKind.
	o.slot = ScalarParameter
	if o.fresh {
		o.slot = r.localSlotKind(o.name, df)
		r.slotLettersSurviveTheShadow(o.name, df)
		if r.localKeepsTheOuterValue(o.name) {
			// A name whose local starts as the outer binding, value and
			// attributes — a freeze among them, which then refuses this
			// line's value. See Runner.MarkLocalKeepsTheOuterValue.
			r.restoreTheOuterBinding(o.name)
			r.restoreTheOuterFreeze(o.name)
		}
		r.localIntegerLetterOwnsTheBase(o.name, df)
	}
	if o.slot == IntegerParameter {
		df.integer, df.base, df.baseNamed = true, r.localSlotBase(o.name), true
		letters.integer, letters.base, letters.baseNamed = df.integer, df.base, df.baseNamed
	}
	// What the name carried before the letters land, which only a
	// reference's refused aim puts back — so held only where the line
	// writes the letter, which nothing below turns on (#6373).
	if df.nameref {
		o.held = r.holdTheDeclaration(o.name)
	}
	if o.hasValue && !o.appends && !df.global && !df.compoundVar {
		// Before this line's letters land and before the value is
		// stored, so the letters it writes are the ones it keeps and the
		// value is read without the ones it drops. See
		// Runner.declarationAssignmentResets.
		if r.optindKeptThroughThis(o.name) && df.namesANumericLetter() {
			// A numeric letter on the line replaces the integer one
			// rather than landing beside it: `typeset -Z3 OPTIND=5` is
			// `typeset -Z 3 -R 3 OPTIND=005` there, as over any name.
			r.attrClear(o.name, attrInteger)
		}
		r.declarationAssignmentResets(o.name, o.fresh, df.export, true)
		if r.unspecified {
			return operandEndsTheBuiltin, r.status
		}
		if r.plusLetterComesOffAfterTheValue(o.name, df) {
			// The value goes through the letters the name carries
			// before this line takes any off, so it lands as they would
			// have shaped it: `typeset -l s=A; typeset +l s=B` holds
			// `b`, and `+L` over `-l -L4` keeps the padding.
			o.value = r.widthPadded(o.name, r.caseFolded(o.name, o.value))
		}
		if r.unspecified {
			return operandEndsTheBuiltin, r.status
		}
	}
	// The kind this line names takes the place of the kind the name had,
	// in the one dialect that answers it that way. Ahead of both the
	// numeric attributes below and the container mark further down,
	// because what it clears is what the name was carrying *before* this
	// line's letters land — see interp/kindletterreplaces.go.
	r.kindLetterReplacesWhatTheNameWas(o.name, df)
	r.noteALetterMakingAFrozenScalarAContainer(o.name, df)
	// A value a produced parameter this line ends hears before it ends,
	// and is then not stored. Not on a fresh local, whose value is the
	// call's own and no message to the shell's producer. See
	// Runner.producedParameterRetyped.
	var heard *string
	if o.hasValue && !o.fresh && !o.appends && !df.global && !df.compoundVar && !df.nameref {
		heard = &o.value
	}
	if r.applyAttributesOver(o.name, df, heard) {
		o.hasValue = false
	}
	if r.optindCursorMadeHere && o.name == "OPTIND" {
		r.optindDeclaredAsTheCursor(df, o.hasValue)
	}
	if o.hasValue && !o.fresh && r.compoundNameHolds(o.name) && r.foldsElements(o.name) {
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
		r.compoundMeetingAnAttribute(o.name)
		if r.unspecified {
			return operandEndsTheBuiltin, r.status
		}
	}
	// Not over a name this scope already holds, which inherits nothing:
	// `f(){ local FOO=a:b; export FOO; typeset FOO; typeset -p FOO }`
	// lists `local -x FOO=a:b` in zsh 5.9.2, measured 2026-10-02, where
	// asking took the attribute off the scope's own local.
	if !df.global && !o.redeclared {
		r.localExportAttribute(o.name, df.export)
		if r.unspecified {
			// See biLocal: an unanswered axis refuses the declaration
			// rather than making it one way and saying so.
			return operandEndsTheBuiltin, r.status
		}
		r.shadowedExport(o.name, o.wasExported)
	}
	// After the shadow, which is what lets the scope put back the outer
	// name's attribute rather than the one this line just gave it.
	r.setHideInScope(o.name, df)
	// An array letter over a reference with nothing to point at, which
	// one column reads as the reference giving way. Ahead of the store
	// below, because what it decides is whether there is a reference
	// there at all for an element to have nowhere to go through. See
	// Semantics.ArrayLetterOverAnUnaimedReferenceDropsIt.
	r.arrayLetterTakesAnUnaimedReference(o.name, df)
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	if !r.markDeclaredCompound(o.name, o.fresh, df, o.hasValue) {
		// One kind of array declared over the other, and the dialect
		// will not have it: the operand is refused and the next one is
		// still declared, which is the shape every other per-operand
		// refusal in this loop takes.
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
	}
	return operandGoesOn, 0
}

// operandReference takes the freeze off where the line says so, refuses a
// value of the wrong kind, and answers the `n` letter, which makes the name a
// reference and stores nothing.
func (r *Runner) operandReference(l *declarationLine, o *declaredOperand, df *declareFlags) (operandStep, int) {
	// A `+r` over a name the mode froze is taken and takes nothing away.
	// See Runner.restrictedFreezeIsNotTheAttribute.
	if df.readonly && df.readonlyOff && !r.restrictedFreezeIsNotTheAttribute(o.name) {
		if code := r.removeReadonly(o.name, o.hasValue); code != 0 {
			return operandEndsTheBuiltin, code
		}
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
	}
	if o.hasValue && r.inconsistentTypeRefused(o.name, o.fresh, *df) {
		return operandEndsTheBuiltin, r.status
	}
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	if df.nameref && r.namerefRefusesACompoundLiteral(l.complaintName, o.name) {
		// The `n` letter beside a **parenthesized** value, which is a
		// container and not a name to point at. The refusal is reported
		// and the letter goes; the literal still lands, because the
		// column that reports this one is not the column that ends the
		// script over it. See interp/nameref.go — and note that the
		// status is carried on r.assignFailed rather than returned,
		// since a builtin answering anything but 0 is exactly what keeps
		// Runner.assignOperands from landing the literal at all.
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		df.nameref = false
	}
	if !df.nameref || r.namerefLetterIsDropped(*df) {
		return operandGoesOn, 0
	}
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
	frozen := r.attrHas(o.name, attrReadonly) && !df.readonlyOff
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
	adopts := !o.fresh || r.prefixEntryIsInThisCell(o.name)
	if code := r.declareNameref(l.complaintName, o.name, o.value, *df,
		o.hasValue, o.appends, frozen, adopts, o.held, o.fresh); code != 0 {
		l.status = code
		if r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		r.assignFailed = true
		return operandDone, 0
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
		r.markReadonly(o.name)
	}
	return operandDone, 0
}

// operandStore stores this operand's value, or declares the name where it
// carries none, and then freezes it where the line says so.
func (r *Runner) operandStore(o *declaredOperand, df *declareFlags) (operandStep, int) {
	switch {
	case o.hasValue && r.arrayLiteralHiddenByQuotingUnder(o.name, o.value, o.appends, o.writtenGlobal):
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
			return operandEndsTheBuiltin, r.status
		}
	case o.hasValue && df.compoundVar:
		// The value on a `-C` operand is the *name of a variable to copy
		// from* rather than a value to store, and the kind travels with
		// it: `typeset -C d=c` is a compound, `typeset -C d=x` over a
		// scalar `x` is a plain scalar, and a name nobody set leaves the
		// target unset. Ahead of the append branch because that spelling
		// is not one this shell reaches — `typeset -C d+=c` is `d+:
		// invalid variable name` there. See interp/compoundcopy.go.
		r.compoundDeclarationValue(o.name, o.value)
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
	case o.hasValue && o.appends:
		// `declare a+=2` joins what the name is holding, through
		// whatever its attributes make of the join — see
		// declarationAppend. The axis that says this operand is read at
		// all was answered in builtinNames.
		if !r.declarationAppend(r.orName(o.valueTarget, o.name), o.value, df.global, o.fresh) {
			return operandEndsTheBuiltin, r.status
		}
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
		if !df.global {
			r.declarationAssignmentResets(o.name, o.fresh, df.export, false)
			if r.unspecified {
				return operandEndsTheBuiltin, r.status
			}
		}
	case o.hasValue && df.global:
		r.setGlobalVar(r.orName(o.valueTarget, o.name), o.value)
		if r.unspecified || r.ctl == controlExit {
			return operandEndsTheBuiltin, r.status
		}
	case o.hasValue && o.slot == ArrayParameter && o.valueTarget == "":
		r.setDeclaredSlotArray(o.name, o.value)
	case o.hasValue:
		r.setVarAs(r.orName(o.valueTarget, o.name), o.value, assignedByDeclaration)
		if r.ctl == controlExit {
			// See biExport: the failure's status is the one that stands.
			return operandEndsTheBuiltin, r.status
		}
	default:
		if step, code := r.operandDeclaredEmpty(o, df); step != operandGoesOn {
			return step, code
		}
	}
	if df.readonly && !df.readonlyOff {
		r.markReadonly(o.name)
	}
	return operandGoesOn, 0
}

// operandDeclaredEmpty is an operand carrying no value: a deferred name
// listed, a standing declaration said back, or the name declared empty.
func (r *Runner) operandDeclaredEmpty(o *declaredOperand, letters *declareFlags) (operandStep, int) {
	noLetters := o.noLetters
	if r.deferredNameListsAsAnOperand(o.name, noLetters, o.redeclared) {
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
		r.printf("%s\n", o.name)
		return operandDone, 0
	}
	if r.valuelessDeclarationLists(o.name, noLetters, o.redeclared) {
		// Said back and nothing more: the value is unchanged, which
		// is why this does not return — the branch below still runs
		// and still decides nothing here.
		r.listStandingDeclaration(o.name)
	}
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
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
	if r.declarationCarriesAnArrayLiteral(o.name) {
		return operandGoesOn, 0
	}
	df := *letters
	// Whether `set -a` marks the name is asked of a name this
	// line brings into being, which `-g` through a reference
	// does not do (see below). See markADeclaredNameForAllexport.
	born := r.nothingStandsUnder(o.name, o.fresh) && (!df.global || !o.followedAReference)
	r.declareEmpty(o.name, o.fresh, df.export || df.readonly,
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
		df.leavesAnAttribute() || (df.global && o.followedAReference),
		df.inherit || r.LocalInheritsTheOuterValue(), false)
	// The mark's own question can go unanswered, and unlike the
	// one above nothing after it would carry the refusal: the
	// last operand returns the line's status (#7283).
	r.markADeclaredNameForAllexport(o.name, born, o.fresh)
	if r.unspecified {
		return operandEndsTheBuiltin, r.status
	}
	return operandGoesOn, 0
}
