// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

import (
	"slices"

	"github.com/blairham/sh/syntax"
)

// The counted slot: what `${a[k]=word}` and `${a[k]?word}` leave at an indexed
// array's missing element in the column whose operator reaches the element as
// a place (#7208). See Semantics.AssignOrErrorOperatorLeavesACountedSlot.
//
// It is a third state, neither an element nor nothing. Measured 2026-12-26 on
// ksh93u+ 2012-08-01, `-c`, five runs a row, all deterministic. After
// `a=(p q); : ${a[3]=x}`:
//
//	"${a[3]}" / ${#a[3]}                   empty / 0
//	"${a[3]-d}" "${a[3]=d}" ${a[3]?}       empty, empty, quiet: set
//	"${a[3]:-d}" "${a[3]:=y}"              d, y (stored): null
//	"${a[3]+s}", [[ -v a[3] ]]             empty, false: unset
//	${#a[@]}                               3: counted
//	${!a[@]}, "${a[@]}", typeset -p a      0 1 / p q / ([0]=p [1]=q)
//	a+=(r) / ${a[-1]-u}                    r at [4] / empty: it holds the end
//	a[3]=z / unset 'a[3]'                  an element, count 3 / count 2
//	( echo ${#a[@]} ) / b=("${a[@]}")      3 / b counts 2
//
// Whether a listing shows a slot depends on one thing: whether the elements
// and slots together are every position from 0 to the highest. When they
// are, each slot is listed as an element holding nothing, and the compact
// listing writes it as nothing at all (not `''`):
//
//	a=(p q); : ${a[2]=x}                   keys 0 1 2, words p q "", (p q )
//	a=(p q); unset 'a[1]'; : ${a[1]=x}     keys 0 1, (p )
//	typeset -a a; : ${a[1]=x}; a[0]=z      keys 0 1, (z )
//	a=(p q); : ${a[3]=x} ${a[2]=x}         four keys and words, (p q  )
//
// and when they are not, the slots are counted and listed nowhere, unless no
// element is left at all. Then the keys are `0`, there are no words and the
// listing is `([0]=)`, however many slots there are and wherever they stand:
//
//	typeset -a a; : ${a[1]=x} ${a[3]=x}    count 2, keys 0, no words, ([0]=)
//	unset a; : ${a[3]=x}                   count 1, keys 0, ([0]=)
//	typeset -a a; : ${a[1]=x}; a[2]=z      count 2, keys 2, ([2]=z)
//
// Where a slot is made is the rule with the one exception: at any missing
// position the operator names, unless the array has never held anything (it
// is unset, or only declared) and the position is the first. There the
// operator is ordinary: `typeset -a a; echo "<${a[0]=x}>"` stores x and
// `${a[0]?m}` refuses. An array that has held an element and lost it is not
// that: `a=(p); unset 'a[0]'; : ${a[0]?m}` is quiet and counts 1, and
// `typeset -a a; : ${a[1]=x}; : ${a[0]?m}` is quiet too, the slot at 1
// having made the array something.
//
// A scalar reached this way becomes the array of its one value with the slot
// past it (`x=s; : ${x[1]=y}` is `(s )`, count 2), and a compound, which is
// what `a=()` makes in that column, an array holding the slot alone. See
// scalarElementLeavesASlot.

// isSlot reports whether pos holds a counted slot.
func (a *IndexedArray) isSlot(pos int) bool {
	if a == nil || a.slots == nil {
		return false
	}
	_, found := slices.BinarySearch(a.slots, pos)
	return found
}

// addSlot puts a counted slot at pos, where nothing is held. A position an
// element holds is left as it is.
func (a *IndexedArray) addSlot(pos int) {
	if a.Has(pos) {
		return
	}
	at, found := slices.BinarySearch(a.slots, pos)
	if found {
		return
	}
	a.slots = slices.Insert(a.slots, at, pos)
}

// dropSlot takes the slot at pos away, if there is one, which every write and
// every unset of the position does.
func (a *IndexedArray) dropSlot(pos int) {
	if a.slots == nil {
		return
	}
	at, found := slices.BinarySearch(a.slots, pos)
	if !found {
		return
	}
	a.slots = slices.Delete(a.slots, at, at+1)
	if len(a.slots) == 0 {
		a.slots = nil
	}
}

// slotsCopy is the slots' positions, a copy the caller may keep.
func (a *IndexedArray) slotsCopy() []int {
	if a == nil {
		return nil
	}
	return slices.Clone(a.slots)
}

// slotCount is how many counted slots the array holds.
func (a *IndexedArray) slotCount() int {
	if a == nil {
		return 0
	}
	return len(a.slots)
}

// listsSlots reports whether the array's slots are listed: there are some,
// and the elements and slots together are every position from 0 to the
// highest.
func (a *IndexedArray) listsSlots() bool {
	if a.slotCount() == 0 {
		return false
	}
	lo, hi, _ := a.bounds()
	return lo == 0 && a.Len()+a.slotCount() == hi+1
}

// listedSubscripts is subscripts with the slots among them where they are
// listed — what a listing of keys, values or a declaration walks.
func (a *IndexedArray) listedSubscripts() []int {
	if !a.listsSlots() {
		return a.subscripts()
	}
	_, hi, _ := a.bounds()
	out := make([]int, hi+1)
	for i := range out {
		out[i] = i
	}
	return out
}

// listedAt is the element a listing writes at pos: the element there, or for
// a listed slot one holding nothing, which a declaration writes as nothing at
// all.
func (a *IndexedArray) listedAt(pos int) Element {
	if a.isSlot(pos) {
		return Element{Kind: ElementDeclaredAndEmpty}
	}
	return a.Get(pos)
}

// slotsOnly reports whether the array holds slots and no element, the shape
// whose keys are `0` and whose declaration is `([0]=)` wherever the slots
// stand, unless they are listed.
func (a *IndexedArray) slotsOnly() bool {
	return a.Len() == 0 && a.slotCount() > 0 && !a.listsSlots()
}

// unlistedSlots is what `${#a[@]}` adds to the words it counted: the slots
// no listing showed. Zero for anything but a whole-array count of a stored
// indexed array.
func (r *Runner) unlistedSlots(e *syntax.ParamExpr) int {
	if !r.wholeArrayIndex(e) || r.assocDeclared(e.Name) {
		return 0
	}
	a, ok := r.arraysLookup(r.throughNameref(e.Name))
	if !ok || a.slotCount() == 0 || a.listsSlots() {
		return 0
	}
	return a.slotCount()
}

// slotPosition is the position subscript n names in a, counting a negative
// one back from the end the slots hold too.
func (r *Runner) slotPosition(a Array, n int) int {
	if n < 0 {
		return a.pastTheEnd() + n
	}
	return n - r.arrayBase()
}

// elementIsASlot answers a read of the missing element subscript n names in
// the stored indexed array name: whether it reads as set and empty because a
// counted slot is there, or because e's operator has just made one.
//
// `+` never sees one: a slot is unset to it, and to `-v`. Both are the reads
// that ask the store only (Runner.askTheStoreOnly), which is what is checked,
// so `[[ -v a[k] ]]` is answered without an operator on the node. Called only
// once the element is known to be missing.
func (r *Runner) elementIsASlot(e *syntax.ParamExpr, name string, n int) bool {
	if e.Op == syntax.ParamAlternate || r.askingTheStoreOnly || r.expandErr || r.ctl == controlExit {
		return false
	}
	if r.assocDeclared(name) {
		return false
	}
	a, ok := r.arraysLookup(name)
	if !ok {
		return false
	}
	pos := r.slotPosition(a, n)
	if pos < 0 {
		return false
	}
	if a.isSlot(pos) {
		return true
	}
	if !operatorReachesAPlace(e) {
		return false
	}
	if pos == 0 && a.Len() == 0 && a.slotCount() == 0 && !r.attrHas(name, attrHeldAnElement) {
		// Never held anything, and the first position: the operator is
		// ordinary there.
		return false
	}
	if !r.ask(r.sem().AssignOrErrorOperatorLeavesACountedSlot,
		"`${a[k]=word}` or `${a[k]?word}` leaving a counted slot at an indexed array's missing element") {
		return false
	}
	b := a.shallowClone()
	b.addSlot(pos)
	r.storeSlotted(name, b)
	r.slotMadeTheArraySomething(name)
	return true
}

// scalarElementLeavesASlot is elementIsASlot for a name holding a scalar: the
// value is the array's one element, at the base, and the operator leaves a
// slot at the position past it that subscript n names. Measured 2026-12-27
// on ksh93u+ 2012-08-01, `-c`, five runs a row (#7843):
//
//	x=s; echo "<${x[1]=y}>"; typeset -p x    <>, typeset -a x=(s ), count 2
//	x=s; : ${x[1]?m}                         quiet, the same array
//	x=s; : ${x[2]=y}                         typeset -a x=([0]=s), count 2
//	x=; : ${x[1]=y}                          typeset -a x=('' )
//	x=s; : ${x[0]=y}                         x=s: the place is there
//	x=s; : ${x[1]:=y}                        typeset -a x=(s y)
//
// A compound variable reaches here too, its value being its rendering, and
// there the slot is all the array holds (#7844):
//
//	a=(); : ${a[1]=x}; typeset -p a          typeset -a a=([0]=), count 1
//	c=(m=1); : ${c[1]=x}; echo ${c.m}        1: the member stays
//	a=(); : ${a[0]=x}                        typeset -C a=(): left alone
func (r *Runner) scalarElementLeavesASlot(e *syntax.ParamExpr, name, value string, n int) bool {
	if e.Op == syntax.ParamAlternate || r.askingTheStoreOnly || r.expandErr || r.ctl == controlExit ||
		!operatorReachesAPlace(e) || e.Indirect || r.assocDeclared(name) || r.DynamicParameter(name) {
		return false
	}
	pos := n - r.arrayBase()
	if pos <= 0 {
		return false
	}
	if !r.ask(r.sem().AssignOrErrorOperatorLeavesACountedSlot,
		"`${a[k]=word}` or `${a[k]?word}` leaving a counted slot at an indexed array's missing element") {
		return false
	}
	a := ArrayOf(Element{Str: value})
	if r.isCompoundVariable(name) {
		// A compound's text is not an element: the array holds the slot
		// alone, as for a name holding nothing, and the members stay, as
		// under any write through a subscript. See
		// Runner.compoundVariableSubscripted.
		a = NewArray(0)
		r.compoundVariableSubscripted(name)
	}
	a.addSlot(pos)
	r.storeSlotted(name, a)
	r.slotMadeTheArraySomething(name)
	return true
}

// storeSlotted stores a holding a slot just made, over a freeze if the name
// has one: the operator stores no value, and the slot is made over a frozen
// name as over any other. Measured 2026-12-27 on ksh93u+ 2012-08-01, `-c`,
// five runs a row (#7848):
//
//	readonly a=(p); : ${a[3]=x}; typeset -p a   typeset -r -a a=([0]=p), count 2
//	readonly a=(p); : ${a[3]?m}                 the same, quiet
//	readonly x=s; echo "<${x[1]?m}>"            <>, typeset -r -a x=(s )
//	readonly a; : ${a[1]=x}                     typeset -r -a a=([0]=)
//	readonly c=(m=1); : ${c[1]=x}               typeset -r -a c=([0]=)
//	readonly a=(p); : ${a[3]:=x}                a: is read only: `:=` stores
//	typeset -r a=(p q); : ${a[5]=x}; a[6]=y     the slot, then a: is read only
func (r *Runner) storeSlotted(name string, a Array) {
	r.leavingACountedSlot = true
	defer func() { r.leavingACountedSlot = false }()
	r.storeArray(name, a)
}

// A slot outlasts the name's other contents: only a store at its own position
// or `unset` of that element takes it away. Measured 2026-12-27 on ksh93u+
// 2012-08-01, `-c`, five runs a row (#7852):
//
//	a=(p); : ${a[3]=x}; unset a; typeset -p a        typeset -a a=([0]=), count 1
//	… unset a; unset a                               the same
//	… unset a; a+=(z)                                typeset -a a=([4]=z), count 2
//	… unset a; a=z                                   typeset -a a=([0]=z)
//	typeset -u a; : ${a[1]=x}; unset a               typeset -a -u a=([0]=)
//	c=(m=1 n=2); : ${c[1]=x}; unset c; ${c.m}        1: the members stay
//	a=(p); : ${a[3]=x}; a=(q r)                      ([0]=q [1]=r), count 3
//	a=(p); : ${a[3]=x}; a=(q r s t u)                (q r s t u), count 5
//	a=(p); : ${a[3]=x}; unset 'a[3]'; unset a        gone
//	a=(p); : ${a[3]=x}; a[3]=z; unset a              gone
//
// So `unset` of the whole name leaves the slots alone, with the kind and the
// letters, and a literal over the name keeps every slot it does not fill.

// unsetLeavesTheSlots is unset's half: it reports whether name held slots,
// and if it did, takes every element away and leaves the slots.
func (r *Runner) unsetLeavesTheSlots(name string) bool {
	a, ok := r.arraysLookup(name)
	if !ok || a.slotCount() == 0 {
		return false
	}
	b := NewArray(0)
	for _, pos := range a.slotsCopy() {
		b.addSlot(pos)
	}
	r.storeSlotted(name, b)
	return true
}

// slotsOutliveTheLiteral is the literal's half: what a literal replacing
// name's elements builds keeps each slot of before at a position it leaves
// empty. before is the array the name held ahead of the literal.
func slotsOutliveTheLiteral(before Array, built Array) {
	if before == nil || before.slotCount() == 0 {
		return
	}
	for _, pos := range before.slotsCopy() {
		built.addSlot(pos)
	}
}

// slotMadeTheArraySomething records that the array has held something, which
// a slot does as an element would: `typeset -a a; : ${a[1]=x}; : ${a[0]?m}`
// is quiet, and `typeset -a a; : ${a[3]=x}; unset 'a[3]'` still lists
// `([0]=)` with nothing counted. See attrHeldAnElement.
func (r *Runner) slotMadeTheArraySomething(name string) {
	r.attrSet(r.namespaceWriteName(name), attrHeldAnElement)
}

// absentNameLeavesASlot is elementIsASlot for a name that holds nothing:
// `unset a; : ${a[3]=x}` makes an array holding one slot, where `${a[0]=x}`
// is the ordinary store. at is the position the subscript evaluated to.
func (r *Runner) absentNameLeavesASlot(e *syntax.ParamExpr, at int) bool {
	if e.Op == syntax.ParamAlternate || r.expandErr || r.ctl == controlExit ||
		!operatorReachesAPlace(e) || e.Indirect {
		return false
	}
	pos := at - r.arrayBase()
	if pos <= 0 || r.assocDeclared(e.Name) {
		return false
	}
	if !r.ask(r.sem().AssignOrErrorOperatorLeavesACountedSlot,
		"`${a[k]=word}` or `${a[k]?word}` leaving a counted slot at an indexed array's missing element") {
		return false
	}
	a := NewArray(0)
	a.addSlot(pos)
	r.storeSlotted(e.Name, a)
	r.slotMadeTheArraySomething(e.Name)
	return true
}
