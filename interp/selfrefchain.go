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
// still says the depth warning and lands nowhere in this shell: `z=7` there
// leaves the shell's own x at 5 (#7987).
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
// Two rows are left: bash puts the letter `export w` and `readonly w` give
// on a cell named w outside the call (`f; declare -p w` is `declare -x w`
// there), and a caller's self reference with a cell behind it makes a fresh
// local of that name in the call that declares through the chain.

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
// nowhere, and then the letter looks at the name, says the circular warning
// and goes nowhere either. Over a self reference with no cell of the shell's
// behind it the letter's look says the depth warning after it as well, where
// applies says the line puts a letter on rather than taking one off. See the
// tables above.
func (r *Runner) exportOverAChainToASelfReference(name, value string, hasValue, applies bool) bool {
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
	if applies && !r.shellHasACellFor(end) {
		r.warnAboutNamerefDepth(name)
	}
	return true
}

// declarationRefusedOverAChainToASelfReference is a `declare` or `typeset`
// operand, without `-g` or a reference letter, whose value cannot aim the
// call's own self reference its chain reaches, and reports whether it was
// one. The write is made and refused here, ahead of the line's letters,
// which land nowhere.
//
// **The refusal decides whether the letters land.** Measured 2026-12-28 on
// bash 5.3.20, script files and `-c`, five runs a row, every run identical,
// as `x=5; f() { local -n x=x; local -n z=x; LINE; declare -p x z; }; f`:
//
//	declare -x z=1         `z: circular`, `x: circular`, ``declare: `1':
//	declare -i z=1         invalid variable name for name reference``, 1,
//	declare -r z=1         and `declare -n x="x"`, `declare -n z="x"`:
//	declare -t z=1         no letter on either
//
// Here the letter was left on z (`declare -nx z="x"`).
func (r *Runner) declarationRefusedOverAChainToASelfReference(
	name, value string, df declareFlags, hasValue, appends bool,
) bool {
	if !hasValue || appends || df.nameref || df.namerefOff || df.array || df.assoc || df.compoundVar ||
		!isPlainName(name) || r.namerefTargetIsAName(value) || !r.isNameref(name) {
		return false
	}
	if _, cycle, _ := r.namerefWalk(name); !cycle {
		return false
	}
	if _, ok := r.declarationReachesASelfReference(name, assignedByDeclaration); !ok {
		return false
	}
	r.setVarAs(name, value, assignedByDeclaration)
	return true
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
