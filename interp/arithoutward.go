// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import "slices"

// An arithmetic element read or store through a reference that resolves
// outward reaches the shell's own cell, as `${x[1]}` and `x[1]=z` do
// (Runner.readArraySubscript, Runner.containerWriteResolvesOutward).
//
// **The access decides how many circular warnings, and the cycle does not.**
// Measured 2026-12-27 on bash 5.3.20, `-c` with `X` as `$0`, five runs a row,
// every run identical, as `x=(a 7); g(){ declare -n x=y y=x; LINE; }; g;
// declare -p x`, the same with `local -n x=x` in place of the cycle, and the
// mixed cycle `declare -n y=x; x=(a 7); g(){ declare -n x=y; LINE; }; g`:
//
//	echo $((x[1]))         two, `7`
//	(( x[1] = 3 ))         three, 0, and the shell's own x[1] is 3
//	(( x[4] = 9 ))         three, and x gains [4]
//	(( x[1] += 3 ))        five: the read's two and the store's three
//	(( x[1]++ ))  (( ++x[1] ))   five, and x[1] is 8
//	echo $(( x[x[1]-6] ))  four: the subscript's read says its own two
//	(( x[1] = 3 )) over `declare -A x`   two: a table's store says one fewer
//
// Here every read answered 0 and every store went the scalar way, with the
// depth warning, and left the shell's own array alone (#7939).
//
// `let` says more than `(( ))` over the same text, and **the operand
// decides it**: each operand that reaches an element through the reference
// says one more, at its first such access, and a plain `=` store into such
// an element says one more again when its right side reaches one:
//
//	let "x[1]"           three     let "x[1]" "x[1]"      six
//	let "x[1] = 3"       four      let "x[0] = 2, x[1]"   six
//	let "x[0] + x[1]"    five      let "x[0] = x[1]"      seven
//	let "x[0] += x[1]"   eight     let "x[0] = x[1] = 3"  eight
//	let "x[1] = 1/0"     one, then the division refusal: the store's extra is
//	                     said when its target is read, before the right side
//
// and `(( x[0] = x[1] ))` is five, `let "x[1] = x"` five (a scalar read on
// the right side earns nothing), `let "y2 = x[1]"` three.

// arithOutwardState is the arithmetic element accesses through a reference
// resolving outward that are under way.
type arithOutwardState struct {
	// lifted is the names whose shadow over the shell's own cell is off
	// (Runner.liftToTheShellsOwnCell), newest last. An element access
	// meanwhile — a subscript reading the same name — says its warnings and
	// reads the cell already in place.
	lifted []string
	// letSaid is whether this `let` operand has said its extra warning.
	letSaid bool
	// letPending is the plain `=` element stores whose right side is being
	// evaluated under `let`, innermost last: true while the extra a right
	// side reaching an element earns is still owed.
	letPending []bool
	// paidRead is the name whose next element read has said its warnings
	// already. See Runner.payOutwardRead.
	paidRead string
}

// elementResolvesOutward reports whether an arithmetic element of name is
// reached through a reference resolving outward, or through one whose shadow
// is already off.
func (r *Runner) elementResolvesOutward(name string) bool {
	return slices.Contains(r.arithOutward.lifted, name) || r.referenceResolvesOutward(name)
}

// arithElementResolvesOutward is an arithmetic element read, or with store
// an element store, naming a reference that resolves outward: the warnings
// the access says ahead of its subscript, and the shadow over the shell's
// own cell taken off until the function handed back puts it on again. The
// put-back is nil where an access under way already took the shadow off;
// outward is false where name is no such reference.
//
// A store says two here and its third once the element is written, and only
// where the cell is not a table: `(( x[1/0] = 1 ))` is two warnings and then
// the division refusal.
func (r *Runner) arithElementResolvesOutward(name string, store bool) (putBack func(), outward bool) {
	if !r.elementResolvesOutward(name) {
		return nil, false
	}
	if !slices.Contains(r.arithOutward.lifted, name) {
		putBack = r.liftToTheShellsOwnCell(name)
	}
	if !store && r.arithOutward.paidRead == name {
		r.arithOutward.paidRead = ""
		return putBack, true
	}
	r.letOutwardAccess(name)
	// Said outright rather than counted against an expansion the expression
	// sits in: `${x[$((x[1]=3))]}` is the store's three and the element
	// read's two (see cyclewarnings.go).
	r.sayCycleWarning(name)
	r.sayCycleWarning(name)
	return putBack, true
}

// payOutwardRead says, ahead of the right side of a compound store or the
// subscript of a step, the warnings its read of its own target says, and
// marks that read paid: `(( x[1] += 1/0 ))` and `(( x[1/0]++ ))` are two
// warnings and then the division refusal. The caller puts the previous
// paidRead back once the read is done.
func (r *Runner) payOutwardRead(p arithPlace) {
	if !p.subscripted || !r.elementResolvesOutward(p.name) {
		return
	}
	r.letOutwardAccess(p.name)
	r.sayCycleWarning(p.name)
	r.sayCycleWarning(p.name)
	r.arithOutward.paidRead = p.name
}

// arithStoreOverTheShellsOwnArray reports whether this is an arithmetic
// store through a reference resolving outward onto a shell's own cell that
// holds an indexed array, whose landing says the circular warning where
// every other landing says the depth one or, through the mixed cycle,
// nothing.
//
// **The cell's kind decides, and only under arithmetic.** Measured
// 2026-12-27 on bash 5.3.20, `-c`, five runs a row, every run identical, in
// the cycle, `local -n x=x` and mixed shapes of arithoutward.go's table:
//
//	x=(a 7):  (( x = 3 ))  C C    (( x++ ))  C C C    let x=3 x=4  C C C C
//	x=G:      (( x = 3 ))  C D    (and the mixed cycle C)
//	declare -A x=([k]=v):  (( x = 3 ))  C D, as the scalar
//	x=(a 7):  x=3          D, as the scalar: the assignment is not asked
//
// and x[0] holds the value in every row (#7939).
func (r *Runner) arithStoreOverTheShellsOwnArray(name string) bool {
	if r.arithStoring == arithNotStoring {
		return false
	}
	if lands, mixed := r.cycleThroughTheShellsOwnReference(name); mixed && r.cycleIsAFunctions(lands) {
		name = lands
	}
	sc := r.outermostScopeHolding(name)
	if sc == nil {
		return false
	}
	_, held := sc.savedArray(name)
	return held
}

// unlift forgets the newest lift of name, when its shadow goes back on.
func (s *arithOutwardState) unlift(name string) {
	for i := len(s.lifted) - 1; i >= 0; i-- {
		if s.lifted[i] == name {
			s.lifted = slices.Delete(s.lifted, i, i+1)
			return
		}
	}
}

// letOutwardAccess says the extras `let` adds for an element access through
// a reference resolving outward. Nothing outside `let`.
func (r *Runner) letOutwardAccess(name string) {
	if r.inBuiltin != "let" {
		return
	}
	s := &r.arithOutward
	if !s.letSaid {
		s.letSaid = true
		r.sayCycleWarning(name)
	}
	if n := len(s.letPending); n > 0 && s.letPending[n-1] {
		s.letPending[n-1] = false
		r.sayCycleWarning(name)
	}
}

// letStoreResolvesOutward is the target of an arithmetic store under `let`
// naming an element through a reference resolving outward, read before the
// right side is evaluated: the access is said there, and a plain `=` store
// is marked pending until popLetStore. It reports whether it marked one.
func (r *Runner) letStoreResolvesOutward(p arithPlace, op string) bool {
	if r.inBuiltin != "let" || !p.subscripted {
		return false
	}
	if !slices.Contains(r.arithOutward.lifted, p.name) && !r.referenceResolvesOutward(p.name) {
		return false
	}
	r.letOutwardAccess(p.name)
	if op != "=" {
		return false
	}
	r.arithOutward.letPending = append(r.arithOutward.letPending, true)
	return true
}

// popLetStore ends the pending store letStoreResolvesOutward marked.
func (r *Runner) popLetStore() {
	r.arithOutward.letPending = r.arithOutward.letPending[:len(r.arithOutward.letPending)-1]
}
