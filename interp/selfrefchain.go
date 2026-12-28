// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "github.com/blairham/sh/syntax"

// chainEndsAtAnOutwardSelfReference reports whether target, the name a write
// through a reference resolved to, is a call's reference aimed at its own
// name and refers out to the shell's own name, in the dialect where a write
// through the chain lands there. Measured 2026-12-27 on ksh93u+, `x=5;
// function f { typeset -n x=x; typeset -n z=x; z=3; }; f; echo $x` prints 3,
// where bash 5.3.20 leaves 5 (#7979). See
// Semantics.WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName.
func (r *Runner) chainEndsAtAnOutwardSelfReference(target string) bool {
	return r.referenceResolvesOutward(target) &&
		r.sem().WriteThroughAReferenceToASelfReferenceReachesTheShellsOwnName == Yes
}

// outwardSelfReferenceAtTheEnd walks the references from name and answers
// the call's self reference the walk ends on, where that is not name itself
// and a write through the chain lands where it reads. The walk stops at the
// first name aimed at itself, and at the dialect's depth.
func (r *Runner) outwardSelfReferenceAtTheEnd(name string) (string, bool) {
	seen := name
	for range namerefDepth {
		next, ok := r.nameref[seen]
		if !ok {
			return "", false
		}
		if next == seen {
			return seen, seen != name && r.chainEndsAtAnOutwardSelfReference(seen)
		}
		seen = next
	}
	return "", false
}

// selfReferenceTheReadReaches walks the references from name and answers the
// reference aimed at its own name the walk reaches first, where that is not
// name itself and the walk gets there inside the dialect's depth. A read
// through name reads what that self reference reads.
//
// **Whether the walk meets a self reference decides the read**, and not the
// depth the walk would otherwise give up at. Measured 2026-12-28 on bash
// 5.3.20, script files, five runs a row, every run identical:
//
//	x=5; f() { local -n x=x; local -n z=x; echo "[$z]"; }; f
//	                    `warning: z: circular name reference`, then `[5]`
//	x=5; f() { local -n x=x; local -n y=x; local -n z=y; echo "[$z]"; }; f
//	                    the same: the walk passes y on its way to x
//	f() { declare -gn q=q; local -n w=q; echo "[$w]"; }; q=4; f
//	                    `w: circular`, and `[]`: q is the shell's own
//	                    self reference, whose read is empty
//	declare -n a=b b=a; echo "[$a]"
//	                    a cycle with no self reference on it, untouched
//
// So the read reaches the self reference and answers as a read of it does,
// warning about the name it started from. A write through the same chain
// says the depth warning and leaves the shell's own x at 5 (#7987): `z=7`
// there lands on the shell's own z instead (see
// Runner.depthWriteLandsOnTheShellsOwnCell, #8050).
func (r *Runner) selfReferenceTheReadReaches(name string) (string, bool) {
	limit := r.sem().NamerefDepthLimit
	if limit <= 0 {
		// A dialect with no depth of its own already walks the chain to the
		// self reference and reads it there (#7979).
		return "", false
	}
	seen := name
	for range limit + 1 {
		next, ok := r.nameref[seen]
		if !ok || next == "" || next == name {
			return "", false
		}
		if next == seen {
			return seen, seen != name
		}
		seen = next
	}
	return "", false
}

// chainReachesASelfReference reports whether a read through name reads a self
// reference further along its chain, which is said as a circular reference
// however far the walk would have gone. See Runner.selfReferenceTheReadReaches.
func (r *Runner) chainReachesASelfReference(name string) bool {
	_, ok := r.selfReferenceTheReadReaches(name)
	return ok
}

// Writes through a chain to a self reference, route by route.
//
// **The route decides what a write through the chain says, and where it
// lands.** Measured 2026-12-28 on bash 5.3.20, script files, five runs a
// row, every run identical, each LINE run as `x=5; f() { local -n x=x; local
// -n z=x; LINE; }; f`, leaving out the pair the declaration of x says
// (#8008):
//
//	z=7, z+=1, read z      `z: maximum nameref depth (8) exceeded`, 0
//	((z=3)), let z=3       `z: circular`, then the depth warning, 0
//	((z+=3)), ((z++))      `z: circular` twice, then the depth warning
//	for z in q; do …       the depth warning, and the body runs with
//	                       `$z` reading 5: z is not re-aimed at q
//	z=1 true               `z: circular`, 0
//	export z=1             the depth warning, then `z: circular`, 0, and
//	readonly z=1           z takes no letter
//	export z               `z: circular`, 0, no letter
//	declare z=1            `z: circular`, `x: circular`, then
//	local z=1              ``declare: `1': invalid variable name for
//	typeset z=1            name reference``, 1, x still aimed at x
//	declare z=y            the two warnings, 0, and x now aimed at y
//
// and the same with a third reference between z and x. The shell's own x is
// 5 after every row. So the declaration that makes locals reaches the self
// reference and aims it, and every other route writes through z and lands
// nowhere, the assignment's depth warning beside whatever the route's own
// look at z says.

// declarationReachesASelfReference answers the self reference a declaration
// of name, a reference in a cycle, aims instead, where `declare`, `typeset`
// or `local` writes name with a value and its chain reaches a self
// reference. See the table above.
func (r *Runner) declarationReachesASelfReference(name string, form assignForm) (string, bool) {
	switch {
	case form == assignedByDeclaration && (r.inBuiltin == "declare" || r.inBuiltin == "typeset"):
	case form == assignedAnyhow && r.inBuiltin == "local":
	default:
		return "", false
	}
	end, ok := r.selfReferenceTheReadReaches(name)
	if !ok || !r.referenceIsThisCallsOwn(end) || !r.shellHasACellFor(end) {
		// A self reference the call did not make, or one with no cell of
		// the shell's behind it, is the next table's.
		return "", false
	}
	return end, true
}

// Writes through the call's own reference to a self reference with no cell
// of the shell's behind it.
//
// **Whether the shell has a cell of the self reference's name decides.**
// Measured 2026-12-28 on bash 5.3.20, script files and `-c`, five runs a
// row, every run identical, each LINE run as `f() { declare -gn q=q; local
// -n w=q; LINE; }; f`, leaving out the pair the declaration of q says
// (#8018):
//
//	declare w=y            `w: circular` twice, 0, and w now aimed at y
//	declare w=1            `w: circular` twice, then ``declare: `1':
//	local w=1, typeset w=1 invalid variable name for name reference``, 1,
//	declare -x w=1         w still aimed at q and carrying no letter
//	declare -x w=y         the pair, 0, `declare -nx w="y"`
//	declare w              the pair, 0
//	declare -n w           the pair and one more
//	declare w+=y           the pair, 0, and w aimed at qy
//	declare -i w=y         the pair, 1, nothing said, `declare -in w="q"`
//	export w=1             the depth warning, `w: circular`, the depth
//	readonly w=1           warning again, 0, and w takes no letter
//	export w, readonly w   `w: circular`, then the depth warning
//	export -n w            `w: circular` alone
//
// and the same where q is a caller's `local -n q=q` and no q stands outside
// the calls, and over the call's own `local -n x=x; local -n z=x` where no x
// stands outside: q is the shell's own name here, and is itself the self
// reference. The minimal pair is the same line `f() { local -n x=x; local
// -n z=x; declare z=y; }; f` with and without `x=5` (or `declare x`) in
// front: with it x is aimed at y and the warnings are about z and x (the
// table above), without it z is aimed at y and both warnings are about z.
// A `local x` in a caller is not a cell of the shell's, and leaves the
// second answer.
//
// So a declaration over this chain is a declaration over a reference that
// resolves outward (Runner.declarationOverAnOutwardReference and
// Runner.declarationAimsTheReference say the same rows), and `export` says
// one depth warning more than it says where the cell is there.
//
// The letter `export w` and `readonly w` give lands on the shell's own cell
// named w outside the call (Runner.exportLandsOnTheShellsOwnCell), and a
// caller's self reference with a cell behind it is declared afresh in the call
// that declares through the chain (Runner.declarationLandsOnASelfReference).

// shellHasACellFor reports whether the shell holds a cell of its own under
// name, set or declared, behind every call that shadowed it. A name no call
// shadowed is the reference itself, which has none.
func (r *Runner) shellHasACellFor(name string) bool {
	sc := r.outermostScopeHolding(name)
	if sc == nil {
		return false
	}
	b := bindingFromScope(sc, name)
	return b.valueExists || b.arrayExists || b.assocExists || b.readonly ||
		(b.exportedSaid && b.exported) || b.attrs != (nameAttributes{})
}

// chainReachesASelfReferenceWithNoCell reports whether name is the running
// call's own reference and its chain reaches a self reference the shell
// holds no cell for. See the table above.
func (r *Runner) chainReachesASelfReferenceWithNoCell(name string) bool {
	if !isPlainName(name) || !r.referenceIsThisCallsOwn(name) {
		return false
	}
	end, ok := r.selfReferenceTheReadReaches(name)
	return ok && !r.shellHasACellFor(end)
}

// exportOverAChainToASelfReference is an `export` or `readonly` operand
// whose chain reaches a self reference, and reports whether it was one: the
// value is written through the chain, which says the depth warning and lands
// on the shell's own cell of the operand's name, and then the letter looks at
// the name and says the circular warning. Over a self reference the shell has
// a cell behind, the letter goes on that cell (see
// Runner.letterLandsOnTheShellsOwnCell). Over one with no cell of the shell's
// behind it the letter's look says the depth warning after it as well, where
// mark is the letter the line puts on (nil where it takes one off), and the
// operand then lands on the shell's own cell of its name (see
// Runner.exportLandsOnTheShellsOwnCell). See the tables above.
func (r *Runner) exportOverAChainToASelfReference(name, value string, hasValue bool, mark func(string)) bool {
	if !isPlainName(name) {
		return false
	}
	end, ok := r.selfReferenceTheReadReaches(name)
	if !ok {
		return false
	}
	if !r.referenceIsThisCallsOwn(end) && !r.referenceIsThisCallsOwn(name) {
		// A chain the call reached from outside is left as it was.
		return false
	}
	if hasValue {
		r.setVarAs(name, value, assignedByDeclaration)
	}
	r.warnAboutACycle(name)
	if r.shellHasACellFor(end) {
		r.letterLandsOnTheShellsOwnCell(end, mark)
		return true
	}
	if mark != nil {
		r.warnAboutNamerefDepth(name)
	}
	r.exportLandsOnTheShellsOwnCell(name, value, hasValue, mark)
	return true
}

// letterLandsOnTheShellsOwnCell is the letter of an `export` or `readonly`
// operand over a chain to a self reference the shell has a cell behind: it
// goes on that cell, the self reference's own name past every call that
// shadowed it, and `export -n` takes it off there. The operand's value went
// to the shell's own cell of the operand's name, with no letter (see
// Runner.depthWriteLandsOnTheShellsOwnCell).
//
// **The self reference's cell takes the letter, the operand's takes the
// value.** Measured 2026-12-28 on bash 5.3.20, script files and `-c`, five
// runs a row, every run identical, each LINE run as `x=5; f() { local -n
// x=x; local -n z=x; LINE; }; f; declare -p z x`:
//
//	export z              `z: circular`, z not found, `declare -x x="5"`
//	export z=1            the depth warning, `z: circular`, `declare -- z="1"`
//	                      and `declare -x x="5"`
//	readonly z            `z: circular`, z not found, `declare -r x="5"`
//	readonly z=1          as `export z=1`, with `declare -r x="5"`
//	export -n z=1         as `export z=1`, with `declare -- x="5"`
//	export -n z           after `export x=5`, `declare -- x="5"`
//	export z=1 z=2        each operand's pair, `z="2"`, `declare -x x="5"`
//
// and the same where x is a caller's `local -n x=x` and z the call's own, and
// past a caller's `local x=H`, which still reads H, while a child of the call
// is handed x=5. Here the letter went nowhere and the value with it (#8050).
func (r *Runner) letterLandsOnTheShellsOwnCell(name string, mark func(string)) {
	putBack := r.liftToTheShellsOwnCell(name)
	if putBack == nil {
		return
	}
	defer putBack()
	switch {
	case mark != nil:
		mark(name)
	case r.inBuiltin == "export":
		r.exportedPut(name, false)
	}
}

// depthWriteLandsOnTheShellsOwnCell is a write through a chain to a self
// reference, which says the depth warning: the value lands on the shell's own
// cell of the name written, past every call that shadowed it, as an
// assignment to that cell would, and the reference is left aimed where it
// was. Measured 2026-12-28 on bash 5.3.20, script files and `-c`, five runs a
// row, every run identical, each LINE run as `x=5; f() { local -n x=x; local
// -n z=x; LINE; }; f; declare -p z x`:
//
//	z=7, read z <<< 7,       `declare -- z="7"`, x still 5, and z still
//	printf -v z 7,           `declare -n z="x"` inside the call
//	for z in 7, let z=7,
//	((z=7))
//	z+=1                     `z="1"`, and `z="G1"` after `z=G;`
//	z=3+4, z+=5              `declare -i z="7"` after `declare -i z=2;`
//	z=7                      `declare -x z="7"` after `export z=E;`, and
//	                         under `set -a`
//
// and the same past a caller's `local z=H`, which still reads H, and with no
// `x=5` in front. Here the value landed nowhere (#8050).
func (r *Runner) depthWriteLandsOnTheShellsOwnCell(name, value string, form assignForm) {
	if !isPlainName(name) {
		return
	}
	putBack := r.liftToTheShellsOwnCell(name)
	if putBack == nil {
		return
	}
	defer putBack()
	r.setVarAs(name, value, form)
	if form != assignedByDeclaration {
		// setVarAs marks a declaration's store for `set -a` and leaves the
		// rest to the assignment's caller, which took this one as refused.
		r.markForAllexport(name)
	}
}

// depthWriteJoins is what an append through a chain to a self reference
// joins: the value of the shell's own cell the write lands on (see
// Runner.depthWriteLandsOnTheShellsOwnCell), and "" for every other cycle.
func (r *Runner) depthWriteJoins(name string) string {
	if !r.isADepthWrite(name) {
		return ""
	}
	sc := r.outermostScopeHolding(name)
	if sc == nil {
		return ""
	}
	return bindingFromScope(sc, name).value
}

// isADepthWrite reports whether a write to name goes through a chain to a
// self reference, and so lands on the shell's own cell of name.
func (r *Runner) isADepthWrite(name string) bool {
	return isPlainName(name) && r.cycleIsAFunctions(name) && r.chainReachesASelfReference(name)
}

// liftForADepthJoin takes the call's references off the shell's own cell of
// name for the length of an append's join, so that the cell's letters decide
// it as they decide the store: `declare -i z=2` in front of `z+=3` is 5.
// Nil where name is no such write. See Runner.depthWriteLandsOnTheShellsOwnCell.
func (r *Runner) liftForADepthJoin(name string) func() {
	if !r.isADepthWrite(name) {
		return nil
	}
	return r.liftToTheShellsOwnCell(name)
}

// exportMark is the letter an `export` line puts on, nil where it takes it
// off.
func (r *Runner) exportMark(applies bool) func(string) {
	if !applies {
		return nil
	}
	return func(name string) { r.exportedPut(name, true) }
}

// readonlyMark is the letter a `readonly` line puts on, nil where it puts
// none.
func (r *Runner) readonlyMark(freezes bool) func(string) {
	if !freezes {
		return nil
	}
	return r.freezeWithoutDeferring
}

// exportLandsOnTheShellsOwnCell is the end of an `export` or `readonly`
// operand over a chain to a self reference with no cell of the shell's behind
// it: the shell's own cell of the operand's name, past every call that
// shadowed it, takes the letter and loses its value, or takes the value where
// the line puts no letter on.
//
// **The operand's own name is where it lands.** Measured 2026-12-28 on bash
// 5.3.20, script files and `-c`, five runs a row, every run identical, each
// LINE run as `PRE f() { declare -gn q=q; local -n w=q; LINE; }; f; declare
// -p w`:
//
//	export w, export w=1      `declare -x w`, with no PRE, `w=G;` or
//	                          `export w=G;`; `declare -ix w` after
//	                          `declare -i w=3;`
//	readonly w, readonly w=1  `declare -r w`, and `declare -rx w` after
//	                          `export w=G;`
//	export -n w=1             `declare -- w="1"`, `declare -x w="1"` after
//	                          `export w=G;`
//	export -n w               nothing, and `w=G` stays as it was
//
// and the same past a caller's `local w=H`, which still reads H, over a
// caller's `local -n q=q`, and over the call's own `local -n x=x; local -n
// z=x` with z the operand. Here nothing outside the call took either (#8036).
func (r *Runner) exportLandsOnTheShellsOwnCell(name, value string, hasValue bool, mark func(string)) {
	putBack := r.liftToTheShellsOwnCell(name)
	if putBack == nil {
		return
	}
	defer putBack()
	switch {
	case mark != nil:
		r.varsDel(name)
		mark(name)
	case hasValue:
		r.setVarAs(name, value, assignedByDeclaration)
	}
}

// declarationLandsOnASelfReference answers the name a `declare`, `typeset` or
// `local` operand lands on instead of name, where name is a reference whose
// chain reaches a self reference the shell has a cell behind: the self
// reference's own name, declared in the running call. It says the operand's
// circular warning and the self reference's, or has the declaration of the
// self reference say its own pair with the operand's first.
//
// **Where the shell has a cell, the self reference is what the declaration
// declares.** Measured 2026-12-28 on bash 5.3.20, script files and `-c`, five
// runs a row, every run identical, each LINE run as `x=5; f() { local -n
// x=x; local -n z=x; LINE; declare -p x z; }; f`, leaving out the pair the
// declaration of x says:
//
//	declare -x z=y           `z: circular`, `x: circular`, 0, and
//	local -x z=y             `declare -nx x="y"`, `declare -n z="x"`: the
//	typeset -x z=y           letter goes to x with the aim
//	declare -x z, local -x z the pair, 0, `declare -nx x="x"`
//	declare z, declare +x z  the pair, 0, nothing moved
//	declare -r z             the pair, 0, `declare -nr x="x"`
//	declare -i z=y           the pair, 1, `declare -in x="x"`
//	declare z+=y             the pair, 0, x aimed at `xy`
//	declare -x z=1           the pair, ``declare: `1': invalid variable name
//	declare -i z=1           for name reference``, 1, and no letter on
//	declare -r z=1           either: the refusal comes before the letters
//	declare -t z=1           (#8018)
//
// and the same where z is a caller's reference. Where the self reference is a
// caller's, `q=4; g() { local -n w=q; LINE; declare -p q; }; f() { local -n
// q=q; g; }; f`, the declaration makes a fresh local of its name in the call
// that declares, and the shell's own q stays 4:
//
//	declare w=y, local w=y    `w: circular`, `q: circular`, `declare -- q="y"`
//	declare -x w=y            the pair, `declare -x q="y"`
//	declare w, declare -x w   the pair, `declare -- q`, `declare -x q`
//	declare -i w=2+3          the pair, `declare -i q="5"`
//
// Here the letter went to z and the valueless rows said nothing; the caller's
// rows said the depth warning and made nothing (#8036). The reference letter
// is left as it was, on both chains.
func (r *Runner) declarationLandsOnASelfReference(name string, df *declareFlags) (string, bool) {
	if df.global || df.nameref || df.namerefOff || df.array || df.assoc || df.compoundVar ||
		!isPlainName(name) || !r.isNameref(name) {
		return "", false
	}
	end, ok := r.selfReferenceTheReadReaches(name)
	if !ok || !r.shellHasACellFor(end) {
		return "", false
	}
	switch {
	case r.referenceIsThisCallsOwn(end):
		// The call's own: it is a reference that resolves outward, whose
		// declaration says the pair. The pair opens with the operand.
		r.cyclePairOpensWith = name
	case r.referenceIsThisCallsOwn(name):
		// A caller's: the declaration makes a fresh local of its name.
		r.warnAboutACycle(name)
		r.warnAboutACycle(end)
	default:
		return "", false
	}
	return end, true
}

// elementWriteThroughAChainToASelfReference is an element written through a
// reference aimed at a call's self reference: the write is the self
// reference's own, so it is handed on as one. Measured 2026-12-27 on ksh93u+,
// `x=(a b); function f { typeset -n x=x; typeset -n z=x; z[2]=c; }; f; echo
// ${x[@]}` is `a b c` (#7979).
func (r *Runner) elementWriteThroughAChainToASelfReference(a *syntax.Assign) (*syntax.Assign, bool) {
	if a.Index == nil {
		return nil, false
	}
	end, ok := r.outwardSelfReferenceAtTheEnd(a.Name)
	if !ok {
		return nil, false
	}
	copied := *a
	copied.Name = end
	return &copied, true
}
