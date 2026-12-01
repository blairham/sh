// SPDX-FileCopyrightText: 2026 Blair Hamilton
// SPDX-License-Identifier: Apache-2.0

package interp

// startTheLocalFresh empties the cell a subscripted declaration operand has
// just made local, in the dialect whose local starts fresh: no value of any
// kind, so the element that follows lands in a new indexed array. The freeze
// the shadow has already taken off, and the outer binding is saved by it and
// comes back when the call returns. See
// Semantics.SubscriptedOperandLocalStartsFresh.
func (r *Runner) startTheLocalFresh(name string) {
	for _, s := range []cellSlots{slotScalar, slotArray, slotAssoc} {
		if r.slotsOf(name)&s != 0 {
			r.dropSlot(name, s)
		}
	}
}

// elementLandsInAFreshLocal reports a subscripted declaration operand, met in
// turn, whose utility is about to make its base a fresh local of the running
// call in the dialect whose local starts fresh. The walk then stores nothing
// in the outer cell — not the element, and not a refusal over its freeze —
// and leaves the store to the utility. See
// Semantics.SubscriptedOperandLocalStartsFresh.
func (r *Runner) elementLandsInAFreshLocal(base string, argv []string) bool {
	if r.sem().SubscriptedOperandLocalStartsFresh != Yes || len(r.scopes) == 0 {
		return false
	}
	if !r.operandsAreLocalsOfTheCall(argv) || !r.typesetDeclaresALocalHere() {
		return false
	}
	return !r.scopes[len(r.scopes)-1].shadowsValue(base)
}

// traceAFreshLocalsElement writes the trace line the walk owes such an
// operand, its subscript read as an index — the fresh local is an indexed
// array — and hands the utility the operand at that index, so the subscript
// is not evaluated twice.
func (r *Runner) traceAFreshLocalsElement(argv []string, base, sub, value string, appends bool) []string {
	idx, err := r.subscriptValue(sub)
	if err != nil {
		r.fatal("%s\n", r.subscriptFailure(sub, err))
		return argv
	}
	op := "="
	if appends {
		op = "+="
	}
	at := itoa(idx)
	if r.tracing() {
		d := r.diag()
		r.traceOperandInTurn(r.nameTracedThroughTheReference(base, false, argv)+"["+at+"]"+op, value, d)
	}
	argv[len(argv)-1] = base + "[" + at + "]" + op + value
	return argv
}
